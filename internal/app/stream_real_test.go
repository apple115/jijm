package app

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// TestStreamFramesFromARealTurn replays a recorded turn: testdata/stream_frames.jsonl
// is the sidecar's frames for one real SDK response with
// includePartialMessages on (perf/stream/dump-frames.mjs regenerates it). It
// pins the projection against the shapes the SDK actually sends today, not
// against a hand-written approximation: one API message id, one assistant
// message frame per block, and a text block whose row must grow and then be
// corrected in place.
func TestStreamFramesFromARealTurn(t *testing.T) {
	raw, err := os.ReadFile("testdata/stream_frames.jsonl")
	if err != nil {
		t.Fatalf("read the recorded turn: %v", err)
	}
	var frames []json.RawMessage
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			frames = append(frames, json.RawMessage(line))
		}
	}
	if len(frames) == 0 {
		t.Fatal("the recorded turn is empty")
	}

	a := New("")
	c := a.active()
	var (
		streamedBuilding []string // row text after every text delta
		apiMessageID     string
		finalText        string
		deltas           int
	)
	for _, frame := range frames {
		a.applySDKFor(c, frame)
		var msg struct {
			Type    string `json:"type"`
			Message *struct {
				ID      string `json:"id"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
			Event *struct {
				Type    string `json:"type"`
				Message *struct {
					ID string `json:"id"`
				} `json:"message"`
				Delta *struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"delta"`
			} `json:"event"`
		}
		if err := json.Unmarshal(frame, &msg); err != nil {
			t.Fatalf("frame is not JSON: %v", err)
		}
		switch msg.Type {
		case "stream_event":
			if msg.Event.Type == "message_start" && msg.Event.Message != nil {
				apiMessageID = msg.Event.Message.ID
			}
			if msg.Event.Type == "content_block_delta" && msg.Event.Delta.Type == "text_delta" {
				deltas++
				got := assistantTexts(c)
				if len(got) != 1 {
					t.Fatalf("after delta %d rows = %v, want one growing row", deltas, got)
				}
				streamedBuilding = append(streamedBuilding, got[0])
			}
		case "assistant":
			for _, block := range msg.Message.Content {
				if block.Type == "text" && block.Text != "" {
					finalText = block.Text
				}
			}
		}
	}

	if deltas < 2 {
		t.Fatalf("the recording has %d text deltas, want a streamed block", deltas)
	}
	if apiMessageID == "" || finalText == "" {
		t.Fatalf("the recording lost its message id (%q) or final text (%q)", apiMessageID, finalText)
	}
	for i := 1; i < len(streamedBuilding); i++ {
		if !strings.HasPrefix(streamedBuilding[i], streamedBuilding[i-1]) {
			t.Fatalf("row text is not a growing prefix at delta %d: %q then %q", i, streamedBuilding[i-1], streamedBuilding[i])
		}
	}
	got := assistantTexts(c)
	if len(got) != 1 {
		t.Fatalf("the recorded turn produced %d assistant rows, want 1: %v", len(got), got)
	}
	if got[0] != finalText {
		t.Fatalf("row text = %q, want the complete text %q", got[0], finalText)
	}
	if wantID := "as:" + apiMessageID + ":b"; !strings.HasPrefix(c.items[0].ID, wantID) {
		t.Fatalf("row id = %q, want the streamed block id %q<index>", c.items[0].ID, wantID)
	}
	if c.stream != nil {
		t.Fatal("the result frame left the streaming state behind")
	}
}

// BenchmarkApplyStreamDelta measures one projected delta on a realistic chat:
// the frame is one of the recorded text_delta frames, appended to a chat that
// already holds rows. It prices the token-level work (unmarshal, row lookup,
// item revision) that a partial-message turn repeats per delta.
func BenchmarkApplyStreamDelta(b *testing.B) {
	raw, err := os.ReadFile("testdata/stream_frames.jsonl")
	if err != nil {
		b.Fatalf("read the recorded turn: %v", err)
	}
	var delta []byte
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var frame struct {
			Type  string `json:"type"`
			Event struct {
				Type  string `json:"type"`
				Delta struct {
					Type string `json:"type"`
				} `json:"delta"`
			} `json:"event"`
		}
		if json.Unmarshal([]byte(line), &frame) != nil {
			continue
		}
		if frame.Type == "stream_event" && frame.Event.Delta.Type == "text_delta" {
			delta = []byte(line)
		}
	}
	if delta == nil {
		b.Fatal("no text delta in the recording")
	}
	for _, rows := range []int{0, 200, 1000} {
		b.Run(fmt.Sprintf("rows=%d", rows), func(b *testing.B) {
			a := New("")
			c := a.active()
			for i := range rows {
				a.appendAssistant(fmt.Sprintf("as:old:%d", i), "早先的一段文本")
			}
			a.applySDKFor(c, json.RawMessage(`{"type":"stream_event","uuid":"m0","parent_tool_use_id":null,
				"event":{"type":"message_start","message":{"id":"msg_bench","role":"assistant","content":[]}}}`))
			a.applySDKFor(c, json.RawMessage(`{"type":"stream_event","uuid":"m1","parent_tool_use_id":null,
				"event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`))
			b.ResetTimer()
			for range b.N {
				a.applySDKFor(c, delta)
			}
		})
	}
}
