package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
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

// TestStreamTextGrowsFrameByFrameAndFinalMessageCorrectsIt is the core
// contract: every text delta grows the same row, so the words appear while the
// model writes them, and the complete assistant message that follows replaces
// that row's text instead of adding a second bubble.
func TestStreamTextGrowsFrameByFrameAndFinalMessageCorrectsIt(t *testing.T) {
	a := New("")
	c := a.active()

	// message_start: the API message id every later block frame of this
	// response belongs to.
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e0","session_id":"s","parent_tool_use_id":null,
		"event":{"type":"message_start","message":{"id":"msg_01","role":"assistant","content":[]}}}`))
	// A thinking block must not become an assistant row.
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e1","parent_tool_use_id":null,
		"event":{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e2","parent_tool_use_id":null,
		"event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm"}}}`))
	if got := assistantTexts(c); len(got) != 0 {
		t.Fatalf("thinking block made assistant rows: %v", got)
	}

	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e3","parent_tool_use_id":null,
		"event":{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}}`))
	if got := assistantTexts(c); len(got) != 0 {
		t.Fatalf("an empty block made a row: %v", got)
	}

	want := ""
	for i, delta := range []string{"客户端", "发 SYN", "请求", "建连"} {
		want += delta
		a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"d%d","parent_tool_use_id":null,
			"event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":%q}}}`, i, delta))
		got := assistantTexts(c)
		if len(got) != 1 {
			t.Fatalf("after delta %d rows = %v, want one growing row", i, got)
		}
		if got[0] != want {
			t.Fatalf("after delta %d text = %q, want %q", i, got[0], want)
		}
	}
	streamed := c.items[0].ID

	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e9","parent_tool_use_id":null,
		"event":{"type":"content_block_stop","index":1}}`))
	// The complete assistant message for the same API response: same text.
	a.applySDKFor(c, sdkFrame(t, `{"type":"assistant","uuid":"u1","parent_tool_use_id":null,
		"message":{"id":"msg_01","role":"assistant","content":[{"type":"text","text":%q}]}}`, want))

	got := assistantTexts(c)
	if len(got) != 1 || got[0] != want {
		t.Fatalf("after the complete message rows = %v, want one row %q", got, want)
	}
	if c.items[0].ID != streamed {
		t.Fatalf("the complete message made a new row: %q, streamed row was %q", c.items[0].ID, streamed)
	}
	a.applySDKFor(c, sdkFrame(t, `{"type":"result","subtype":"success","is_error":false}`))
	if c.stream != nil {
		t.Fatal("turn end kept the streaming state")
	}
}

// TestStreamTextKeepsBlockOrderAroundToolUse pins the row order: a text block,
// the tool call the model then makes, and the text after it stay in the order
// they were generated.
func TestStreamTextKeepsBlockOrderAroundToolUse(t *testing.T) {
	a := New("")
	c := a.active()

	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e0","parent_tool_use_id":null,
		"event":{"type":"message_start","message":{"id":"msg_02","role":"assistant","content":[]}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e1","parent_tool_use_id":null,
		"event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e2","parent_tool_use_id":null,
		"event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"我先读一下。"}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e3","parent_tool_use_id":null,
		"event":{"type":"content_block_stop","index":0}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"assistant","uuid":"u1","parent_tool_use_id":null,
		"message":{"id":"msg_02","role":"assistant","content":[{"type":"text","text":"我先读一下。"}]}}`))
	// The tool call of the same response, then a second text block.
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e4","parent_tool_use_id":null,
		"event":{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call_1","name":"Read"}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e5","parent_tool_use_id":null,
		"event":{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"file_path\":"}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e6","parent_tool_use_id":null,
		"event":{"type":"content_block_stop","index":1}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"assistant","uuid":"u2","parent_tool_use_id":null,
		"message":{"id":"msg_02","role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"Read","input":{"file_path":"/tmp/a.go"}}]}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e7","parent_tool_use_id":null,
		"event":{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e8","parent_tool_use_id":null,
		"event":{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"读完了，结论在上面。"}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e9","parent_tool_use_id":null,
		"event":{"type":"content_block_stop","index":2}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"assistant","uuid":"u3","parent_tool_use_id":null,
		"message":{"id":"msg_02","role":"assistant","content":[{"type":"text","text":"读完了，结论在上面。"}]}}`))

	var kinds []string
	for _, item := range c.items {
		switch item.Kind {
		case ChatAssistant:
			kinds = append(kinds, "text:"+item.Text)
		case ChatTool:
			kinds = append(kinds, "tool:"+item.ToolName)
		}
	}
	want := []string{"text:我先读一下。", "tool:Read", "text:读完了，结论在上面。"}
	if strings.Join(kinds, "|") != strings.Join(want, "|") {
		t.Fatalf("rows = %v, want %v", kinds, want)
	}
}

// TestStreamTextReplayDoesNotDoubleTheText covers a reconnect that resends a
// block from its start: the row is reset by content_block_start, not appended
// to, so a replayed delta sequence cannot double the words.
func TestStreamTextReplayDoesNotDoubleTheText(t *testing.T) {
	a := New("")
	c := a.active()
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e0","parent_tool_use_id":null,
		"event":{"type":"message_start","message":{"id":"msg_03","role":"assistant","content":[]}}}`))

	play := func(start string, deltas ...string) {
		a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":%q,"parent_tool_use_id":null,
			"event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`, start))
		for i, delta := range deltas {
			a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":%q,"parent_tool_use_id":null,
				"event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}}`, fmt.Sprintf("%s-%d", start, i), delta))
		}
	}
	play("a", "客户端", "发 SYN")
	// The same block replayed from its start, as a reconnected reader sees it.
	play("b", "客户端", "发 SYN", "请求建连")

	got := assistantTexts(c)
	if len(got) != 1 || got[0] != "客户端发 SYN请求建连" {
		t.Fatalf("replayed stream rows = %v, want one row without doubled text", got)
	}
}

// TestStreamTextSurvivesAProjectionRestart covers the app restarting mid-turn:
// the streaming state is gone but its rows came back from the document, so the
// complete message still corrects them instead of adding a duplicate.
func TestStreamTextSurvivesAProjectionRestart(t *testing.T) {
	a := New("")
	c := a.active()
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e0","parent_tool_use_id":null,
		"event":{"type":"message_start","message":{"id":"msg_04","role":"assistant","content":[]}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e1","parent_tool_use_id":null,
		"event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e2","parent_tool_use_id":null,
		"event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"半句话"}}}`))
	// The restart: only the rows remain.
	c.stream = nil

	a.applySDKFor(c, sdkFrame(t, `{"type":"assistant","uuid":"u1","parent_tool_use_id":null,
		"message":{"id":"msg_04","role":"assistant","content":[{"type":"text","text":"半句话，补完了。"}]}}`))

	got := assistantTexts(c)
	if len(got) != 1 || got[0] != "半句话，补完了。" {
		t.Fatalf("rows after a mid-turn restart = %v, want the streamed row corrected", got)
	}
}

// TestStreamTextTagsSubagentRows keeps a subagent's streamed narration out of
// the conversation: its frames carry parent_tool_use_id, exactly like the
// complete messages the SDK already forwarded.
func TestStreamTextTagsSubagentRows(t *testing.T) {
	a := New("")
	c := a.active()
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e0","parent_tool_use_id":"task-tool",
		"event":{"type":"message_start","message":{"id":"msg_05","role":"assistant","content":[]}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e1","parent_tool_use_id":"task-tool",
		"event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e2","parent_tool_use_id":"task-tool",
		"event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Let me check."}}}`))

	if len(c.items) != 1 || !c.items[0].Subagent {
		t.Fatalf("subagent stream rows = %+v, want one tagged row", c.items)
	}
}

// TestStreamTextThrottlesDocumentWrites pins the write policy: deltas inside
// the 200ms window update the row but not the document, and the block's stop
// flushes the whole text.
func TestStreamTextThrottlesDocumentWrites(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)

	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e0","parent_tool_use_id":null,
		"event":{"type":"message_start","message":{"id":"msg_06","role":"assistant","content":[]}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e1","parent_tool_use_id":null,
		"event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`))
	// The row is created with the first tokens, so the document has it once.
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e2","parent_tool_use_id":null,
		"event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"第一段"}}}`))
	for i := range 20 {
		a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"t%d","parent_tool_use_id":null,
			"event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"字"}}}`, i))
	}
	if got := c.items[0].Text; got != "第一段"+strings.Repeat("字", 20) {
		t.Fatalf("live row text = %q", got)
	}
	stored := loadChatDocItems(t, svc, c.meta.ID)
	if len(stored) != 1 || stored[0].Text != "第一段" {
		t.Fatalf("document rows during the burst = %+v, want the first delta only", stored)
	}

	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e3","parent_tool_use_id":null,
		"event":{"type":"content_block_stop","index":0}}`))
	stored = loadChatDocItems(t, svc, c.meta.ID)
	if len(stored) != 1 || stored[0].Text != c.items[0].Text {
		t.Fatalf("document text after the block stop = %+v, want %q", stored, c.items[0].Text)
	}
}

// TestAssistantWithoutStreamKeepsItsUuidRow pins the old path: with partial
// messages off, or for a message the stream never announced, the complete
// message keeps its own uuid-based row id and nothing is lost.
func TestAssistantWithoutStreamKeepsItsUuidRow(t *testing.T) {
	a := New("")
	c := a.active()
	a.applySDKFor(c, sdkFrame(t, `{"type":"assistant","uuid":"u1","parent_tool_use_id":null,
		"message":{"id":"msg_07","role":"assistant","content":[{"type":"text","text":"一次到齐。"}]}}`))
	if len(c.items) != 1 || c.items[0].ID != "as:u1:0" || c.items[0].Text != "一次到齐。" {
		t.Fatalf("rows = %+v, want the uuid-based row", c.items)
	}
}

// TestStreamTextReachesTheView checks the projection's output is what the view
// draws: a chat frame taken mid-stream shows the words that have arrived so
// far, under the turn's own row, before the complete message exists.
func TestStreamTextReachesTheView(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p", Path: "/srv/project", Machine: "chat-box"}}
	c := a.active()
	c.meta.ProjectID = "p"
	tt := ui.NewTester(a.View, float32(1200), float32(760))
	tt.Frame()

	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e0","parent_tool_use_id":null,
		"event":{"type":"message_start","message":{"id":"msg_08","role":"assistant","content":[]}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e1","parent_tool_use_id":null,
		"event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e2","parent_tool_use_id":null,
		"event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"正在写"}}}`))
	tt.Frame()
	if !tt.HasText("正在写") {
		t.Fatalf("the partial text is not on screen: %q", tt.Texts())
	}
}

func TestStreamLongTextPacesTheScreenAndFlushesAtTheBlockStop(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p", Path: "/srv/project", Machine: "chat-box"}}
	c := a.active()
	c.meta.ProjectID = "p"
	tt := ui.NewTester(a.View, float32(1200), float32(760))
	tt.Frame()

	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e0","parent_tool_use_id":null,
		"event":{"type":"message_start","message":{"id":"msg_11","role":"assistant","content":[]}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e1","parent_tool_use_id":null,
		"event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`))
	first := strings.Repeat("开头一段很长的话。", 80)
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e2","parent_tool_use_id":null,
		"event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"%s"}}}`, first))
	if got := c.items[0].Text; got != first {
		t.Fatalf("row text after the first delta = %d bytes", len(got))
	}
	tt.Frame()
	if !tt.HasText("开头一段很长的话") {
		t.Fatalf("the first delta is not on screen")
	}

	c.stream.blocks["msg_11:0"].shownAt = time.Now()
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e3","parent_tool_use_id":null,
		"event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"%s"}}}`, "后面才到的半句。"))
	if got := c.items[0].Text; got != first+"后面才到的半句。" {
		t.Fatalf("row text after the second delta = %d bytes", len(got))
	}
	tt.Frame()
	if tt.HasText("后面才到的半句") {
		t.Fatalf("a paced delta reached the screen before the interval")
	}

	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e4","parent_tool_use_id":null,
		"event":{"type":"content_block_stop","index":0}}`))
	tt.Frame()
	if !tt.HasText("后面才到的半句") {
		t.Fatalf("the block stop did not flush the full text")
	}
}

// TestCompleteMessageReplayKeepsOneRow covers the dedupe the resume path needs:
// the same complete assistant frame delivered twice (a reconnected reader, a
// repeated delivery) updates its row instead of claiming the next one, so the
// message cannot end up on screen twice.
func TestCompleteMessageReplayKeepsOneRow(t *testing.T) {
	a := New("")
	c := a.active()
	frame := sdkFrame(t, `{"type":"assistant","uuid":"u1","parent_tool_use_id":null,
		"message":{"id":"msg_09","role":"assistant","content":[{"type":"text","text":"一次到齐。"}]}}`)
	a.applySDKFor(c, frame)
	a.applySDKFor(c, frame)
	if got := assistantTexts(c); len(got) != 1 || got[0] != "一次到齐。" {
		t.Fatalf("replayed complete message rows = %v, want one row", got)
	}

	// The same after a streamed turn: the second delivery must not fall
	// through to a uuid row beside the streamed one.
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e0","parent_tool_use_id":null,
		"event":{"type":"message_start","message":{"id":"msg_10","role":"assistant","content":[]}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e1","parent_tool_use_id":null,
		"event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e2","parent_tool_use_id":null,
		"event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"半句"}}}`))
	streamed := sdkFrame(t, `{"type":"assistant","uuid":"u2","parent_tool_use_id":null,
		"message":{"id":"msg_10","role":"assistant","content":[{"type":"text","text":"半句，说完。"}]}}`)
	a.applySDKFor(c, streamed)
	a.applySDKFor(c, streamed)
	got := assistantTexts(c)
	if len(got) != 2 || got[1] != "半句，说完。" {
		t.Fatalf("rows after a streamed replay = %v, want one streamed row corrected", got)
	}
}

// TestStreamTextReplayKeepsLaterBlocksOnTheirOwnRows covers a reconnect that
// replays block 0 before block 2 completes: the replayed start must not append
// a second row, or the complete message after it claims the wrong row and the
// later block overwrites the earlier text.
func TestStreamTextReplayKeepsLaterBlocksOnTheirOwnRows(t *testing.T) {
	a := New("")
	c := a.active()
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e0","parent_tool_use_id":null,
		"event":{"type":"message_start","message":{"id":"msg_04","role":"assistant","content":[]}}}`))

	play := func(index int, start string, text string) {
		a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":%q,"parent_tool_use_id":null,
			"event":{"type":"content_block_start","index":%d,"content_block":{"type":"text","text":""}}}`, start, index))
		a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":%q,"parent_tool_use_id":null,
			"event":{"type":"content_block_delta","index":%d,"delta":{"type":"text_delta","text":%q}}}`, start+"-d", index, text))
		a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":%q,"parent_tool_use_id":null,
			"event":{"type":"content_block_stop","index":%d}}`, start+"-s", index))
	}
	play(0, "a", "第一段")
	play(0, "b", "第一段")
	a.applySDKFor(c, sdkFrame(t, `{"type":"assistant","uuid":"u1","parent_tool_use_id":null,
		"message":{"id":"msg_04","role":"assistant","content":[{"type":"text","text":"第一段"}]}}`))
	play(2, "c", "第二段")
	a.applySDKFor(c, sdkFrame(t, `{"type":"assistant","uuid":"u2","parent_tool_use_id":null,
		"message":{"id":"msg_04","role":"assistant","content":[{"type":"text","text":"第二段"}]}}`))

	got := assistantTexts(c)
	if strings.Join(got, "|") != "第一段|第二段" {
		t.Fatalf("replayed rows = %v, want each block once in order", got)
	}
}

// TestStreamTextLateDeltaKeepsLaterBlocksOnTheirOwnRows covers the other
// reconnect shape: a delta arrives after the block stop without a new
// content_block_start. The fallback row must not be appended twice either.
func TestStreamTextLateDeltaKeepsLaterBlocksOnTheirOwnRows(t *testing.T) {
	a := New("")
	c := a.active()
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"e0","parent_tool_use_id":null,
		"event":{"type":"message_start","message":{"id":"msg_05","role":"assistant","content":[]}}}`))

	play := func(index int, start string, text string) {
		a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":%q,"parent_tool_use_id":null,
			"event":{"type":"content_block_start","index":%d,"content_block":{"type":"text","text":""}}}`, start, index))
		a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":%q,"parent_tool_use_id":null,
			"event":{"type":"content_block_delta","index":%d,"delta":{"type":"text_delta","text":%q}}}`, start+"-d", index, text))
		a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":%q,"parent_tool_use_id":null,
			"event":{"type":"content_block_stop","index":%d}}`, start+"-s", index))
	}
	play(0, "a", "第一段")
	// The block was stopped; a lost start means the delta builds the row again.
	a.applySDKFor(c, sdkFrame(t, `{"type":"stream_event","uuid":"a-late","parent_tool_use_id":null,
		"event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"第一段"}}}`))
	a.applySDKFor(c, sdkFrame(t, `{"type":"assistant","uuid":"u1","parent_tool_use_id":null,
		"message":{"id":"msg_05","role":"assistant","content":[{"type":"text","text":"第一段"}]}}`))
	play(2, "c", "第二段")
	a.applySDKFor(c, sdkFrame(t, `{"type":"assistant","uuid":"u2","parent_tool_use_id":null,
		"message":{"id":"msg_05","role":"assistant","content":[{"type":"text","text":"第二段"}]}}`))

	got := assistantTexts(c)
	if strings.Join(got, "|") != "第一段|第二段" {
		t.Fatalf("late-delta rows = %v, want each block once in order", got)
	}
}
