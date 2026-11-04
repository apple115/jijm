package hc

import (
	"context"
	"encoding/base64"
)

// The file methods this milestone calls (docs/architecture.md 4.5, 8.5).
const (
	MethodFileRead  = "file.read"
	MethodFileWrite = "file.write"
)

// FileReadResult is file.read: the text plus the line range that came back.
type FileReadResult struct {
	Text  string `json:"text"`
	First int    `json:"first"`
	Last  int    `json:"last"`
	Lines int    `json:"lines"`
}

// FileResult is file.write: where the bytes went and how many.
type FileResult struct {
	Path  string `json:"path"`
	Bytes int    `json:"bytes"`
}

// FileRead reads a file on on, or on this machine when on is empty. The
// whole file is read: templates are small and the caller wants all of it.
// A missing file comes back as hc's RPCError with "not_found" in the
// message, the same signal runError uses for a missing template.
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

// FileWrite writes content to path on on, or on this machine when on is
// empty. content is plain text on this side; hc's data parameter is base64
// on the wire.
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
