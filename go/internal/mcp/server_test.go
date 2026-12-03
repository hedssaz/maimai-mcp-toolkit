package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

func fixtureServer(t *testing.T) *Server {
	t.Helper()
	frozen, err := LoadPublic(os.DirFS("../../../contracts"), "public", "0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	handlers := map[string]Handler{}
	for _, tool := range frozen.Tools {
		handlers[tool.Name] = Adapt(func(_ context.Context, args json.RawMessage) (any, error) {
			return map[string]any{"tool": tool.Name, "args": args}, nil
		})
	}
	s, err := New(frozen, handlers)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestWireExactPublicContractAndEveryRoute(t *testing.T) {
	if os.Getenv("GO_MCP_STDIO_FIXTURE") == "1" {
		if err := fixtureServer(t).Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0) // keep the Go test harness's output out of the protocol
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWireExactPublicContractAndEveryRoute$")
	cmd.Env = append(os.Environ(), "GO_MCP_STDIO_FIXTURE=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	enc := json.NewEncoder(stdin)
	reader := bufio.NewReader(stdout)
	send := func(req map[string]any) {
		t.Helper()
		req["jsonrpc"] = "2.0"
		if err := enc.Encode(req); err != nil {
			t.Fatal(err)
		}
	}
	receive := func() map[string]any {
		t.Helper()
		raw, err := reader.ReadBytes('\n')
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		var frame map[string]any
		if err := json.Unmarshal(raw, &frame); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return frame
	}
	send(map[string]any{"id": "init", "method": "initialize", "params": map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "fixture", "version": "1"}}})
	init := receive()
	initResult := init["result"].(map[string]any)
	if init["id"] != "init" || initResult["protocolVersion"] != "2025-06-18" || initResult["serverInfo"].(map[string]any)["name"] != "maimai-public" {
		t.Fatalf("bad initialize: %v", init)
	}
	send(map[string]any{"method": "notifications/initialized"})
	send(map[string]any{"id": 2, "method": "tools/list"})
	listed := receive()
	if listed["id"] != float64(2) {
		t.Fatalf("unexpected notification reply: %v", listed)
	}
	actual := listed["result"].(map[string]any)["tools"]
	expected := []any{}
	// Independent order; scoring's two entries are part of catalog.
	for _, f := range []string{"catalog", "identity", "oauth", "rankings", "render", "score_query", "scores"} {
		raw, err := os.ReadFile("../../../contracts/public/" + f + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var fragment struct {
			Tools []any `json:"tools"`
		}
		if err := json.Unmarshal(raw, &fragment); err != nil {
			t.Fatal(err)
		}
		expected = append(expected, fragment.Tools...)
	}
	if len(expected) != 60 || !reflect.DeepEqual(actual, expected) {
		t.Fatal("wire contract differs from the frozen 60-tool specification")
	}
	for i, entry := range expected {
		tool := entry.(map[string]any)["name"]
		send(map[string]any{"id": i + 3, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": map[string]any{"x": 1}}})
		response := receive()
		r := response["result"].(map[string]any)
		got := r["structuredContent"].(map[string]any)
		if got["tool"] != tool || got["args"].(map[string]any)["x"] != float64(1) || r["isError"] != false {
			t.Fatalf("bad route %s: %v", tool, response)
		}
	}
	send(map[string]any{"id": 999, "method": "tools/call", "params": map[string]any{"name": "private_unlisted_tool"}})
	if got := receive()["error"].(map[string]any)["code"]; got != float64(-32602) {
		t.Fatalf("unknown tool code: %v", got)
	}
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err = cmd.Wait(); err != nil {
		t.Fatalf("MCP stderr: %s; %v", stderr.String(), err)
	}
}

func TestInvalidInputAndErrorMasking(t *testing.T) {
	c := Contract{Name: "fixture", Version: "1", Tools: []Tool{{"fail", "Test errors", json.RawMessage(`{"type":"object"}`)}}}
	s, err := New(c, map[string]Handler{"fail": func(context.Context, json.RawMessage) (Result, error) {
		return Result{}, errors.New("token=do-not-print")
	}})
	if err != nil {
		t.Fatal(err)
	}
	input := strings.Join([]string{
		"not-json",
		"1",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"bogus"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"fail","arguments":[]}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"fail"}}`,
	}, "\n")
	var output bytes.Buffer
	if err := s.Serve(context.Background(), strings.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	rendered := output.String()
	if strings.Contains(rendered, "do-not-print") {
		t.Fatal("leaked handler error")
	}
	dec := json.NewDecoder(&output)
	for i, code := range []int{-32700, -32600, 0, -32002, -32602, -32603} {
		var out response
		if err := dec.Decode(&out); err != nil {
			t.Fatal(err)
		}
		got := 0
		if out.Error != nil {
			got = out.Error.Code
		}
		if got != code {
			t.Fatalf("frame %d: got code %d want %d", i, got, code)
		}
	}
}

func TestRegistrationMustMatchContract(t *testing.T) {
	tool := Tool{"example", "Example tool", json.RawMessage(`{"type":"object"}`)}
	c := Contract{Name: "fixture", Version: "1", Tools: []Tool{tool}}
	h := func(context.Context, json.RawMessage) (Result, error) { return Text("ok"), nil }
	for _, tc := range []struct {
		name     string
		handlers map[string]Handler
		tools    []Tool
	}{
		{"missing", nil, []Tool{tool}},
		{"extra", map[string]Handler{"example": h, "unknown": h}, []Tool{tool}},
		{"duplicate", map[string]Handler{"example": h}, []Tool{tool, tool}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := c
			c.Tools = tc.tools
			if _, err := New(c, tc.handlers); err == nil {
				t.Fatal("bad registration accepted")
			}
		})
	}
}

func TestApplicationErrorsAndImageRemainToolResults(t *testing.T) {
	c := Contract{Name: "fixture", Version: "1", Tools: []Tool{
		{"domain", "Domain error", json.RawMessage(`{"type":"object"}`)},
		{"image", "Image content", json.RawMessage(`{"type":"object"}`)},
		{"protocol", "Protocol error", json.RawMessage(`{"type":"object"}`)},
	}}
	s, err := New(c, map[string]Handler{
		"domain": func(context.Context, json.RawMessage) (Result, error) {
			r := ToolError("需要先绑定")
			r.StructuredContent = map[string]any{"error": map[string]string{"code": "NOT_BOUND"}}
			return r, nil
		},
		"image": func(context.Context, json.RawMessage) (Result, error) {
			return Result{Content: []Content{{Type: "image", Data: "YQ==", MIMEType: "image/png"}}}, nil
		},
		"protocol": func(context.Context, json.RawMessage) (Result, error) {
			return Result{}, InvalidParams("invalid player reference", map[string]string{"field": "qq"})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	input := strings.NewReader(`{"jsonrpc":"2.0","id":"init","method":"initialize","params":{"protocolVersion":"2024-11-05"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"domain"}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"image"}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"protocol"}}
`)
	var out bytes.Buffer
	if err := s.Serve(context.Background(), input, &out); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(&out)
	for _, want := range []string{`"protocolVersion":"2024-11-05"`, `"isError":true`, `"mimeType":"image/png"`, `"code":-32602`} {
		var frame json.RawMessage
		if err := dec.Decode(&frame); err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(frame, []byte(want)) {
			t.Fatalf("%s missing from %s", want, frame)
		}
	}
}
