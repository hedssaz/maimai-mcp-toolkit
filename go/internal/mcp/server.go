package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

const maxJSONLine = 8 << 20
const latestProtocol = "2025-11-25"

type Content struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MIMEType string `json:"mimeType,omitempty"`
}
type Result struct {
	Content           []Content `json:"content"`
	StructuredContent any       `json:"structuredContent,omitempty"`
	IsError           bool      `json:"isError"`
}

func Text(s string) Result      { return Result{Content: []Content{{Type: "text", Text: s}}} }
func ToolError(s string) Result { r := Text(s); r.IsError = true; return r }

type Handler func(context.Context, json.RawMessage) (Result, error)

type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *RPCError) Error() string                  { return e.Message }
func InvalidParams(message string, data any) error { return &RPCError{-32602, message, data} }
func Internal(message string, data any) error      { return &RPCError{-32603, message, data} }

type Server struct {
	contract Contract
	handlers map[string]Handler
}

func New(c Contract, handlers map[string]Handler) (*Server, error) {
	if err := validateContract(c); err != nil {
		return nil, err
	}
	s := &Server{contract: Contract{Name: c.Name, Version: c.Version}, handlers: make(map[string]Handler, len(c.Tools))}
	for _, t := range c.Tools {
		h := handlers[t.Name]
		if h == nil {
			return nil, fmt.Errorf("missing handler for %s", t.Name)
		}
		s.handlers[t.Name] = h
		t.InputSchema = bytes.Clone(t.InputSchema)
		s.contract.Tools = append(s.contract.Tools, t)
	}
	for name := range handlers {
		if s.handlers[name] == nil {
			return nil, fmt.Errorf("handler is not in contract: %s", name)
		}
	}
	return s, nil
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}
type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

func object(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '{'
}
func validID(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return false
	}
	if raw[0] == '"' {
		return true
	}
	// MCP request IDs must be strings or integers, not null or JSON floats.
	if raw[0] == '-' {
		raw = raw[1:]
	}
	if len(raw) == 0 {
		return false
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
func reply(id json.RawMessage, value any, err *RPCError) response {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return response{JSONRPC: "2.0", ID: id, Result: value, Error: err}
}
func invalid(message string) *RPCError { return &RPCError{Code: -32602, Message: message} }

// Serve runs one MCP session on newline-delimited stdio. It does not log on
// either supplied stream. Callers own the streams; close the input to unblock
// a pending OS read on shutdown.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 4096), maxJSONLine)
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	initialized, ready := false, false
	protocol := ""
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var req request
		if !utf8.Valid(line) || !json.Valid(line) {
			if err := enc.Encode(reply(nil, nil, &RPCError{Code: -32700, Message: "Parse error"})); err != nil {
				return err
			}
			continue
		}
		if !object(line) || json.Unmarshal(line, &req) != nil || req.JSONRPC != "2.0" || req.Method == "" || (len(req.ID) != 0 && !validID(req.ID)) {
			if err := enc.Encode(reply(nil, nil, &RPCError{Code: -32600, Message: "Invalid Request"})); err != nil {
				return err
			}
			continue
		}
		if len(req.ID) == 0 {
			if req.Method == "notifications/initialized" && initialized {
				ready = true
			}
			continue
		}
		var result any
		var rpcErr *RPCError
		if len(req.Params) > 0 && !object(req.Params) {
			rpcErr = invalid("params must be an object")
		} else {
			switch req.Method {
			case "initialize":
				var p struct {
					ProtocolVersion string `json:"protocolVersion"`
				}
				if initialized || json.Unmarshal(req.Params, &p) != nil || p.ProtocolVersion == "" {
					rpcErr = invalid("Invalid initialize request")
					break
				}
				switch p.ProtocolVersion {
				case "2024-11-05", "2025-03-26", "2025-06-18", latestProtocol:
					protocol = p.ProtocolVersion
				default:
					protocol = latestProtocol
				}
				initialized = true
				result = map[string]any{"protocolVersion": protocol, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": s.contract.Name, "version": s.contract.Version}}
			case "ping":
				result = map[string]any{}
			default:
				if !ready {
					rpcErr = &RPCError{Code: -32002, Message: "Server not initialized"}
					break
				}
				switch req.Method {
				case "tools/list":
					result = map[string]any{"tools": s.contract.Tools}
				case "tools/call":
					result, rpcErr = s.call(ctx, req.Params)
				default:
					rpcErr = &RPCError{Code: -32601, Message: "Method not found"}
				}
			}
		}
		if err := enc.Encode(reply(req.ID, result, rpcErr)); err != nil {
			return err
		}
	}
	return scanner.Err()
}
func (s *Server) call(ctx context.Context, params json.RawMessage) (any, *RPCError) {
	var p struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(params, &p) != nil || p.Name == "" {
		return nil, invalid("name must be a nonempty string")
	}
	if len(p.Args) == 0 {
		p.Args = json.RawMessage("{}")
	}
	if !object(p.Args) {
		return nil, invalid("arguments must be an object")
	}
	h := s.handlers[p.Name]
	if h == nil {
		return nil, &RPCError{Code: -32602, Message: "Unknown tool: " + p.Name, Data: map[string]string{"tool": p.Name}}
	}
	res, err := h(ctx, p.Args)
	if err != nil {
		var rpcErr *RPCError
		if errors.As(err, &rpcErr) {
			return nil, rpcErr
		}
		return nil, &RPCError{Code: -32603, Message: "Internal error"}
	}
	if res.Content == nil {
		res.Content = []Content{}
	}
	serialized, err := json.Marshal(res)
	if err != nil {
		return nil, &RPCError{Code: -32603, Message: "Internal error"}
	}
	return json.RawMessage(serialized), nil
}
