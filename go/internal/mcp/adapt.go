package mcp

import (
	"context"
	"encoding/json"
)

// JSON returns a readable text representation as well as the machine-readable
// object. MCP's structuredContent can only represent an object.
func JSON(value any) (Result, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return Result{}, err
	}
	r := Text(string(raw))
	if object(raw) {
		r.StructuredContent = json.RawMessage(raw)
	}
	return r, nil
}

func Adapt(h func(context.Context, json.RawMessage) (any, error)) Handler {
	return func(ctx context.Context, args json.RawMessage) (Result, error) {
		value, err := h(ctx, args)
		if err != nil {
			return Result{}, err
		}
		switch value := value.(type) {
		case Result:
			return value, nil
		case string:
			return Text(value), nil
		default:
			return JSON(value)
		}
	}
}
