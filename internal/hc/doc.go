package hc

import (
	"context"
	"encoding/json"
)

const (
	MethodDocGet = "doc.get"
	MethodDocSet = "doc.set"
)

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

	if string(out.Value) == "null" {
		out.Value = nil
	}
	return out.Value, out.Version, nil
}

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
