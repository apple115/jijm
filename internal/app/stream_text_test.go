package app

import (
	"encoding/json"
	"fmt"
	"testing"
)

func streamFrame(t *testing.T, body string) json.RawMessage {
	t.Helper()
	if !json.Valid([]byte(body)) {
		t.Fatalf("frame is not JSON: %s", body)
	}
	return json.RawMessage(body)
}

func sdkFrame(t *testing.T, format string, args ...any) json.RawMessage {
	t.Helper()
	return streamFrame(t, fmt.Sprintf(format, args...))
}

func assistantTexts(c *chatState) []string {
	var out []string
	for _, item := range c.items {
		if item.Kind == ChatAssistant {
			out = append(out, item.Text)
		}
	}
	return out
}
