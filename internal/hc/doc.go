package hc

import (
	"context"
	"encoding/json"
)

// The document methods this milestone calls (docs/architecture.md 7.1).
const (
	MethodDocGet = "doc.get"
	MethodDocSet = "doc.set"
)

// DocGet reads a document: its value and the version a later doc.set must
// carry. A document that does not exist comes back as hc's RPCError with
// "not_found" in the message; the caller decides whether that means an
// empty value or a failure.
func (c *Client) DocGet(ctx context.Context, name string) (json.RawMessage, uint64, error) {
	var out struct {
		Value   json.RawMessage `json:"value"`
		Version uint64          `json:"version"`
	}
	params := struct {
		Name string `json:"name"`
	}{Name: name}
	if err := c.call(ctx, MethodDocGet, params, &out); err != nil {
		return nil, 0, err
	}
	// A document with no value comes back as JSON null; callers treat that
	// as absent rather than as the four bytes "null".
	if string(out.Value) == "null" {
		out.Value = nil
	}
	return out.Value, out.Version, nil
}

// DocSet writes value under name. version is the version doc.get returned;
// hc rejects the write when the document changed in between, which the
// caller reports so it can read the new version and retry.
func (c *Client) DocSet(ctx context.Context, name string, value any, version uint64) (uint64, error) {
	var out struct {
		Version uint64 `json:"version"`
	}
	params := struct {
		Name    string `json:"name"`
		Value   any    `json:"value"`
		Version uint64 `json:"version"`
	}{Name: name, Value: value, Version: version}
	if err := c.call(ctx, MethodDocSet, params, &out); err != nil {
		return 0, err
	}
	return out.Version, nil
}
