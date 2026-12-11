package app

import (
	"encoding/json"
	"fmt"
	"testing"
)

// streamFrames builds the sidecar's stream_event frames for one block, the way
// the SDK sends them: the API message id arrives with message_start and every
// later frame of that message is identified by it alone.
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

// assistantTexts lists the assistant rows of one chat, in order.
func assistantTexts(c *chatState) []string {
	var out []string
	for _, item := range c.items {
		if item.Kind == ChatAssistant {
			out = append(out, item.Text)
		}
	}
	return out
}
