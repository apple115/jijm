package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestChatHeaderAgeAndTip pins the relative/absolute pair a message or run
// group header uses: the default stays short, and the hover keeps the full
// timestamp with its year.
func TestChatHeaderAgeAndTip(t *testing.T) {
	now := time.Date(2026, 11, 9, 15, 30, 0, 0, time.Local)
	cases := []struct {
		name string
		at   time.Time
		want string
	}{
		{"zero", time.Time{}, ""},
		{"under a minute", now.Add(-30 * time.Second), "刚刚"},
		{"future clock skew", now.Add(2 * time.Minute), "刚刚"},
		{"minutes", now.Add(-5 * time.Minute), "5 分钟前"},
		{"last minute of the hour", now.Add(-59 * time.Minute), "59 分钟前"},
		{"earlier today", time.Date(2026, 11, 9, 9, 5, 0, 0, time.Local), "09:05"},
		{"yesterday", time.Date(2026, 11, 8, 14, 32, 0, 0, time.Local), "昨天 14:32"},
		{"same year", time.Date(2026, 11, 1, 8, 0, 0, 0, time.Local), "11月1日"},
		{"older year", time.Date(2025, 12, 31, 23, 59, 0, 0, time.Local), "2025-12-31"},
	}
	for _, tc := range cases {
		if got := chatHeaderAge(tc.at, now); got != tc.want {
			t.Errorf("%s: chatHeaderAge = %q, want %q", tc.name, got, tc.want)
		}
	}
	if got, want := chatAgeTip(time.Date(2026, 11, 9, 14, 32, 5, 0, time.Local)), "2026-11-09 14:32"; got != want {
		t.Errorf("chatAgeTip = %q, want %q", got, want)
	}
	if got := chatAgeTip(time.Time{}); got != "" {
		t.Errorf("zero chatAgeTip = %q, want empty", got)
	}
}

// TestChatToolGroupFailureCounts proves a collapsed group can name how many
// calls failed, instead of the all-or-nothing boolean the row status holds.
func TestChatToolGroupFailureCounts(t *testing.T) {
	tools := []ChatItem{
		{Kind: ChatTool, ToolName: "Bash", ToolDetail: "go test ./...", ToolDone: true, ToolOK: false},
		{Kind: ChatTool, ToolName: "Edit", ToolDetail: "main.go", ToolDone: true, ToolOK: false},
		{Kind: ChatTool, ToolName: "Read", ToolDetail: "README.md", ToolDone: true, ToolOK: true},
		{Kind: ChatTool, ToolName: "Bash", ToolDetail: "sleep 1", ToolDone: false},
	}
	running, failed, unknown := chatToolGroupCounts(tools)
	if running != 1 || failed != 2 || unknown != 0 {
		t.Fatalf("counts = running %d, failed %d, unknown %d", running, failed, unknown)
	}
	if got, want := chatToolGroupFailureLabel(failed), "2 个失败"; got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
	tip := chatToolGroupFailureTip(tools)
	if !strings.Contains(tip, "Bash go test ./...") || !strings.Contains(tip, "Edit main.go") {
		t.Errorf("tip does not name both failures: %q", tip)
	}
	if strings.Contains(tip, "README.md") || strings.Contains(tip, "sleep 1") {
		t.Errorf("tip names a call that did not fail: %q", tip)
	}
	if got := chatToolGroupFailureLabel(0); got != "" {
		t.Errorf("label with no failures = %q, want empty", got)
	}
	if tip := chatToolGroupFailureTip([]ChatItem{
		{Kind: ChatTool, ToolName: "Bash", ToolDetail: "ok", ToolDone: true, ToolOK: true},
	}); tip != "" {
		t.Errorf("successful group tip = %q, want empty", tip)
	}

	// A replayed call with no result is unknown, not running, and a failed
	// call's command line is cut to its first line.
	tools = []ChatItem{
		{Kind: ChatTool, ToolName: "Bash", ToolDetail: "first line\nsecond line", ToolDone: false, ToolUnknown: true},
		{Kind: ChatTool, ToolName: "Edit", ToolDetail: "a.go", ToolDone: true, ToolOK: false},
	}
	running, failed, unknown = chatToolGroupCounts(tools)
	if running != 0 || failed != 1 || unknown != 1 {
		t.Fatalf("unknown counts = running %d, failed %d, unknown %d", running, failed, unknown)
	}
	if tip := chatToolGroupFailureTip(tools); tip != "Edit a.go" {
		t.Errorf("failed tip = %q, want only the failed call", tip)
	}
}

// TestChatOutboxStatusNamesSendingAndQueued covers the composer's outbox:
// a send in flight says 发送中, waiting turns add 排队中 N 条, and the
// tooltip lists what is queued while admitting the sidecar's depth has no
// message text of its own.
func TestChatOutboxStatusNamesSendingAndQueued(t *testing.T) {
	chat := &chatState{
		sending: true,
		pending: []pendingTurn{
			{text: "first queued line\nnot this line"},
			{text: "  \n  ", images: []ChatImage{{Name: "shot.png"}}},
		},
		orchQueued: 2,
	}
	label, tip := chatOutboxStatus(chat)
	if want := "发送中 · 排队中 4 条"; label != want {
		t.Fatalf("label = %q, want %q", label, want)
	}
	for _, want := range []string{"first queued line", "[图片] shot.png", "2 条已送达，等待处理"} {
		if !strings.Contains(tip, want) {
			t.Errorf("tip %q does not contain %q", tip, want)
		}
	}
	if strings.Contains(tip, "not this line") {
		t.Errorf("tip leaked the second line: %q", tip)
	}

	label, tip = chatOutboxStatus(&chatState{sending: true})
	if label != "发送中" || tip != "正在发送最新一条消息" {
		t.Errorf("sending only = %q / %q", label, tip)
	}
	label, _ = chatOutboxStatus(&chatState{orchQueued: 3})
	if want := "排队中 3 条"; label != want {
		t.Errorf("queued only = %q, want %q", label, want)
	}
	if label, tip := chatOutboxStatus(&chatState{}); label != "" || tip != "" {
		t.Errorf("idle outbox = %q / %q, want empty", label, tip)
	}
	if label, tip := chatOutboxStatus(nil); label != "" || tip != "" {
		t.Errorf("nil outbox = %q / %q, want empty", label, tip)
	}
}

func TestChatOutboxFirstLine(t *testing.T) {
	cases := []struct{ text, want string }{
		{"", ""},
		{"   \n\t ", ""},
		{"  hello   world \nsecond", "hello world"},
		{"\n\n  first\nsecond", "first"},
	}
	for _, tc := range cases {
		if got := chatOutboxFirstLine(tc.text); got != tc.want {
			t.Errorf("chatOutboxFirstLine(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
	long := strings.Repeat("字", 80)
	if got := chatOutboxFirstLine(long); !strings.HasSuffix(got, "…") || len([]rune(got)) != 73 {
		t.Errorf("long first line = %q", got)
	}
}

func TestChatDisclosureAngle(t *testing.T) {
	if got := chatDisclosureAngle(false); got != -90 {
		t.Errorf("closed angle = %v, want -90 (chevron pointing right)", got)
	}
	if got := chatDisclosureAngle(true); got != 0 {
		t.Errorf("open angle = %v, want 0 (chevron pointing down)", got)
	}
}

// TestChatFilePatchOverflowIsVisible keeps a tool diff that exceeds the
// display limit from disappearing without a trace: the merged ref carries
// the truncation mark, and a failed tool clears both the diff and the mark.
func TestChatFilePatchOverflowIsVisible(t *testing.T) {
	first := chatFileRef{
		path: "a.go", tool: true, counted: true,
		patch: strings.Repeat("a", chatFileTextLimit/2+1),
	}
	second := chatFileRef{
		path: "a.go", tool: true, counted: true,
		patch: strings.Repeat("b", chatFileTextLimit/2+1),
	}
	refs := mergeChatFileRefs(nil, []chatFileRef{first}, "")
	refs = mergeChatFileRefs(refs, []chatFileRef{second}, "")
	if len(refs) != 1 {
		t.Fatalf("merged refs = %d", len(refs))
	}
	if !refs[0].truncated || refs[0].counted || refs[0].patch != "" {
		t.Fatalf("overflow ref = %+v, want truncated and no patch", refs[0])
	}
	// A later tool call cannot make the combined patch fit again.
	refs = mergeChatFileRefs(refs, []chatFileRef{{
		path: "a.go", tool: true, counted: true, patch: "small",
	}}, "")
	if !refs[0].truncated || refs[0].patch != "" {
		t.Fatalf("ref recovered after overflow: %+v", refs[0])
	}

	completed := completedChatFiles(ChatItem{
		ToolDone: false,
		Files:    []chatFileRef{{path: "a.go", tool: true, counted: true, patch: "x", truncated: true}},
	})
	if completed[0].truncated {
		t.Fatalf("failed tool kept the truncation mark: %+v", completed[0])
	}
}

// TestAssistantFileRowsShowTruncatedDiff draws the row: an oversized tool
// diff still tells the person the diff was not kept, rather than passing
// the file off as a plain read.
func TestAssistantFileRowsShowTruncatedDiff(t *testing.T) {
	a, tt, _ := chatFileFixture(t, "[查看](main.go)")
	chat := a.active()
	chat.items = []ChatItem{
		{
			ID: "tool:edit", Kind: ChatTool, ToolName: "Edit", ToolDone: true, ToolOK: true,
			FileOrigin: a.chatFileOriginFor(chat),
			Files:      []chatFileRef{{path: "main.go", tool: true, truncated: true, added: 3, deleted: 1}},
		},
		chat.items[0],
	}
	chat.touchItems()
	a.mirrorActive(chat)
	tt.Frame()
	if !tt.HasText("差异过大") {
		t.Fatalf("truncated diff is silent: %q", tt.Texts())
	}
	if tt.HasText("chat tool diff main.go") {
		t.Fatalf("truncated ref still draws a diff chip: %q", tt.Texts())
	}
}

// TestAssistantFileRowsFoldKeyboard drives the real widget: the fold header
// takes focus, Enter and Space toggle it, and the stored state survives the
// frame.
func TestAssistantFileRowsFoldKeyboard(t *testing.T) {
	a, tt, _ := chatFileFixture(t, chatFileMarkdownRefs(8))
	const label = "chat files more as:files"
	if !tt.HasText("更多 2 个") {
		t.Fatalf("folded toggle missing: %q", tt.Texts())
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.fileMore["as:files"] || !tt.HasText("收起") {
		t.Fatalf("click did not open: open=%v texts=%q", a.fileMore["as:files"], tt.Texts())
	}
	if !tt.Focused(label) {
		t.Fatalf("fold header did not take focus: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.fileMore["as:files"] || !tt.HasText("更多 2 个") {
		t.Fatalf("Enter did not close: open=%v texts=%q", a.fileMore["as:files"], tt.Texts())
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if !a.fileMore["as:files"] || !tt.HasText("收起") {
		t.Fatalf("Space did not open: open=%v texts=%q", a.fileMore["as:files"], tt.Texts())
	}
}
