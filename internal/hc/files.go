package hc

import (
	"context"
	"encoding/base64"
)

const (
	MethodFileRead  = "file.read"
	MethodFileWrite = "file.write"
)

type FileReadResult struct {
	Text  string `json:"text"`
	First int    `json:"first"`
	Last  int    `json:"last"`
	Lines int    `json:"lines"`
}

type FileResult struct {
	Path  string `json:"path"`
	Bytes int    `json:"bytes"`
}

func (c *Client) FileRead(ctx context.Context, on, path string) (string, error) {
	var out FileReadResult
	params := struct {
		Path string `json:"path"`
		On   string `json:"on,omitempty"`
	}{Path: path, On: on}
	if err := c.call(ctx, MethodFileRead, params, &out); err != nil {
		return "", err
	}
	return out.Text, nil
}

func (c *Client) FileWrite(ctx context.Context, on, path, content string) error {
	var out FileResult
	params := struct {
		Path string `json:"path"`
		Data string `json:"data"`
		On   string `json:"on,omitempty"`
	}{
		Path: path,
		Data: base64.StdEncoding.EncodeToString([]byte(content)),
		On:   on,
	}
	return c.call(ctx, MethodFileWrite, params, &out)
}
