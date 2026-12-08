package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestChatHeaderAgeAndTip pins the one relative format the transcript uses:
// now/5m/6h/1d/1w and so on, with the full timestamp in the hover.
func TestChatHeaderAgeAndTip(t *testing.T) {
	now := time.Date(2026, 11, 9, 15, 30, 0, 0, time.Local)
	cases := []struct {
		name string
		at   time.Time
		want string
	}{
		{"zero", time.Time{}, ""},
		{"under a minute", now.Add(-30 * time.Second), "now"},
		{"future clock skew", now.Add(2 * time.Minute), "now"},
		{"minutes", now.Add(-5 * time.Minute), "5m"},
		{"last minute of the hour", now.Add(-59 * time.Minute), "59m"},
		{"earlier today", time.Date(2026, 11, 9, 9, 5, 0, 0, time.Local), "6h"},
		{"yesterday", time.Date(2026, 11, 8, 14, 32, 0, 0, time.Local), "1d"},
		{"same month", time.Date(2026, 11, 1, 8, 0, 0, 0, time.Local), "1w"},
		{"older year", time.Date(2025, 12, 31, 23, 59, 0, 0, time.Local), "10mo"},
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

// TestChatToolFoldLines pins the one-line shape of a tool call: verb,
// short target, and the duration the call or run actually took.
func TestChatToolFoldLines(t *testing.T) {
	start := time.Date(2026, 11, 9, 15, 0, 0, 0, time.Local)
	read := ChatItem{
		Kind: ChatTool, ToolName: "Read",
		ToolDetail: `{"file_path":"/private/tmp/claude-501/-Users-me-Develop-jijm--claude-worktrees-ipad-sketch-works/README.md"}`,
		ToolDone:   true, ToolOK: true, Time: start, ToolEnd: start.Add(420 * time.Millisecond),
	}
	if got, want := chatToolRowFoldLine(read), "Read · ipad-sketch-works · 0.4s"; got != want {
		t.Errorf("lone read line = %q, want %q", got, want)
	}
	bash := ChatItem{
		Kind: ChatTool, ToolName: "Bash", ToolInput: json.RawMessage(`{"command":"hc wait t17d"}`),
		ToolDetail: "hc wait t17d", ToolDone: true, ToolOK: true,
		Time: start.Add(time.Minute), ToolEnd: start.Add(14 * time.Minute),
	}
	if got, want := chatToolRowFoldLine(bash), "hc wait t17d · 13m"; got != want {
		t.Errorf("lone bash line = %q, want %q", got, want)
	}
	group := []ChatItem{
		{Kind: ChatTool, ToolName: "Bash", ToolDetail: "hc read t17d", ToolDone: true, ToolOK: true,
			Time: start.Add(time.Minute), ToolEnd: start.Add(2 * time.Second)},
		bash,
	}
	if got, want := chatToolGroupFoldLine(group), "hc wait t17d · 2 步 · 13m"; got != want {
		t.Errorf("group line = %q, want %q", got, want)
	}
	// A run with a call still working has no final duration.
	group[1].ToolDone, group[1].ToolOK = false, false
	if got, want := chatToolGroupFoldLine(group), "hc wait t17d · 2 步"; got != want {
		t.Errorf("running group line = %q, want %q", got, want)
	}
}

// TestChatParkedEventVocabulary keeps the supervisor's raw event turn in
// product words; the raw text stays available but is never the line.
func TestChatParkedEventVocabulary(t *testing.T) {
	raw := "[event] parked wait t17d ended turn 1 (done). Name: ipad-install-a80. " +
		"Read the resource first: hc read t17d --lines 200. Then decide what to report."
	ev, ok := chatParkedEventOf(raw)
	if !ok || ev.Name != "ipad-install-a80" || ev.State != "完成" || ev.Failed || ev.Raw != raw {
		t.Fatalf("done event = %+v ok=%v", ev, ok)
	}
	lost, ok := chatParkedEventOf("[event] parked wait t7 is lost (turn 3).")
	if !ok || lost.Name != "t7" || lost.State != "已丢失" || !lost.Failed {
		t.Fatalf("lost event = %+v ok=%v", lost, ok)
	}
	if _, ok := chatParkedEventOf("普通消息"); ok {
		t.Fatal("a person's message was read as a parked event")
	}
}

// TestLoneToolFoldsAndExpands keeps a call on one line inside the turn process
// window until the person opens it: the raw JSON waits behind the click.
func TestLoneToolFoldsAndExpands(t *testing.T) {
	a := New("")
	a.chat = []ChatItem{{
		ID: "tool:read", Kind: ChatTool, ToolName: "Read",
		ToolInput:  json.RawMessage(`{"file_path":"/private/tmp/claude-501/-Users-me-Develop-jijm--claude-worktrees-ipad-sketch-works/README.md"}`),
		ToolDetail: `{"file_path":"/private/tmp/claude-501/-Users-me-Develop-jijm--claude-worktrees-ipad-sketch-works/README.md"}`,
		ToolDone:   true, ToolOK: true,
	}}
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if err := tt.Click("turn process 执行过程 · 1 步"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	const header = "process tool Read · ipad-sketch-works"
	if _, ok := tt.Find(header); !ok {
		t.Fatalf("process tool line missing: %q", tt.Texts())
	}
	if tt.HasText("file_path") {
		t.Fatalf("raw JSON is visible while collapsed: %q", tt.Texts())
	}
	if err := tt.Click(header); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("file_path") {
		t.Fatalf("raw JSON is missing when expanded: %q", tt.Texts())
	}
}

// twoToolGroups puts two tool calls in one chat so a test can open both
// details and tell which one Escape closed.
func twoToolGroups(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	a := New("")
	a.chat = []ChatItem{
		toolItem("tool:a1", "alpha-1", true, true),
		toolItem("tool:a2", "alpha-2", true, true),
		{ID: "msg:between", Kind: ChatAssistant, Text: "between"},
		toolItem("tool:b1", "beta-1", true, true),
		toolItem("tool:b2", "beta-2", true, true),
	}
	a.chat[0].ToolSummary = "alpha-detail"
	a.chat[3].ToolSummary = "beta-detail"
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if err := tt.Click("turn process 执行过程 · 4 步"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	return a, tt
}

// TestEscapeClosesMostRecentlyOpenedToolFold opens two tool details and presses
// Escape: the one opened last closes, and the earlier one stays open.
func TestEscapeClosesMostRecentlyOpenedToolFold(t *testing.T) {
	a, tt := twoToolGroups(t)
	if err := tt.Click("process tool alpha-1"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("process tool beta-1"); err != nil {
		t.Fatal(err)
	}
	if !a.toolGroups["tool:a1"] || !a.toolGroups["tool:b1"] {
		t.Fatalf("both tool details should be open: %+v", a.toolGroups)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.toolGroups["tool:b1"] {
		t.Fatalf("Escape left the most recent fold open: %+v", a.toolGroups)
	}
	if !a.toolGroups["tool:a1"] {
		t.Fatalf("Escape closed an older fold: %+v", a.toolGroups)
	}
	if !tt.HasText("alpha-detail") || tt.HasText("beta-detail") {
		t.Fatalf("wrong tool's detail remains: %q", tt.Texts())
	}
}

// TestEscapeDoesNothingAfterTrackedFoldClosed closes the most recent fold
// by its own row, then presses Escape: the older fold stays open.
func TestEscapeDoesNothingAfterTrackedFoldClosed(t *testing.T) {
	a, tt := twoToolGroups(t)
	if err := tt.Click("process tool alpha-1"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("process tool beta-1"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("process tool beta-1"); err != nil {
		t.Fatal(err)
	}
	if a.toolGroups["tool:b1"] || !a.toolGroups["tool:a1"] {
		t.Fatalf("fixture did not close only the newer fold: %+v", a.toolGroups)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !a.toolGroups["tool:a1"] || a.toolGroups["tool:b1"] {
		t.Fatalf("Escape acted on an already closed fold: %+v", a.toolGroups)
	}
}

// TestEscapeDefersToChatSearchAndComposer proves the fold stays out of the
// way of the existing Escape owners: the search input closes first, and the
// composer's text field keeps Escape for itself.
func TestEscapeDefersToChatSearchAndComposer(t *testing.T) {
	a, tt := twoToolGroups(t)
	if err := tt.Click("process tool alpha-1"); err != nil {
		t.Fatal(err)
	}
	if !a.toolGroups["tool:a1"] {
		t.Fatal("fixture did not open the tool detail")
	}
	openSearch(t, a, tt)
	tt.Type("alpha")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.chatSearch.open {
		t.Fatal("Escape did not close the search bar")
	}
	if !a.toolGroups["tool:a1"] {
		t.Fatalf("Escape also collapsed the fold behind the search bar: %+v", a.toolGroups)
	}
	if !tt.Focused("message") {
		t.Fatalf("the composer did not get the keyboard back: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !a.toolGroups["tool:a1"] {
		t.Fatalf("Escape collapsed a fold while the composer owned the keyboard: %+v", a.toolGroups)
	}
	// With the keyboard on a tool row, rather than in a text field, the
	// same key closes the detail: the priority above is not "Escape never".
	if err := tt.Click("process tool beta-1"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.toolGroups["tool:b1"] {
		t.Fatalf("Escape did not close the fold holding the keyboard: %+v", a.toolGroups)
	}
}

// TestParkedEventRendersInProductWords draws the wake line: the raw
// protocol turn never appears, and its worker, state and age do.
func TestParkedEventRendersInProductWords(t *testing.T) {
	a := New("")
	raw := "[event] parked wait t17d ended turn 1 (done). Name: ipad-install-a80. " +
		"Read the resource first: hc read t17d --lines 200. Then decide what to report."
	a.chat = []ChatItem{{ID: "event:1", Kind: ChatUser, Text: raw, Time: time.Now()}}
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if tt.HasText("[event]") || tt.HasText("parked wait") {
		t.Fatalf("raw protocol text is visible: %q", tt.Texts())
	}
	if !tt.HasText("ipad-install-a80") || !tt.HasText("完成") {
		t.Fatalf("worker event is missing its product words: %q", tt.Texts())
	}
}

// TestUserTurnKeepsOneTimestamp draws a turn divider and a tool group: the
// turn header carries the only relative time, and the group's chips no
// longer repeat it.
func TestUserTurnKeepsOneTimestamp(t *testing.T) {
	a := New("")
	at := time.Now().Add(-13 * time.Minute)
	a.chat = []ChatItem{
		{ID: "msg:1", Kind: ChatUser, Text: "可以了", Time: at},
		{ID: "tool:1", Kind: ChatTool, ToolName: "Bash", ToolDetail: "git status",
			ToolDone: true, ToolOK: true, Time: at},
		{ID: "tool:2", Kind: ChatTool, ToolName: "Bash", ToolDetail: "go build ./...",
			ToolDone: true, ToolOK: true, Time: at},
	}
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	stamps := 0
	for _, text := range tt.Texts() {
		if text == "13m" {
			stamps++
		}
	}
	if stamps != 1 {
		t.Fatalf("turn has %d timestamps, want one: %q", stamps, tt.Texts())
	}
	if !tt.HasText("可以了") || !tt.HasText("执行过程 · 2 步") {
		t.Fatalf("turn or process header missing: %q", tt.Texts())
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
		Path: "a.go", Tool: true, Counted: true,
		Patch: strings.Repeat("a", chatFileTextLimit/2+1),
	}
	second := chatFileRef{
		Path: "a.go", Tool: true, Counted: true,
		Patch: strings.Repeat("b", chatFileTextLimit/2+1),
	}
	refs := mergeChatFileRefs(nil, []chatFileRef{first}, "")
	refs = mergeChatFileRefs(refs, []chatFileRef{second}, "")
	if len(refs) != 1 {
		t.Fatalf("merged refs = %d", len(refs))
	}
	if !refs[0].Truncated || refs[0].Counted || refs[0].Patch != "" {
		t.Fatalf("overflow ref = %+v, want truncated and no patch", refs[0])
	}
	// A later tool call cannot make the combined patch fit again.
	refs = mergeChatFileRefs(refs, []chatFileRef{{
		Path: "a.go", Tool: true, Counted: true, Patch: "small",
	}}, "")
	if !refs[0].Truncated || refs[0].Patch != "" {
		t.Fatalf("ref recovered after overflow: %+v", refs[0])
	}

	completed := completedChatFiles(ChatItem{
		ToolDone: false,
		Files:    []chatFileRef{{Path: "a.go", Tool: true, Counted: true, Patch: "x", Truncated: true}},
	})
	if completed[0].Truncated {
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
			Files:      []chatFileRef{{Path: "main.go", Tool: true, Truncated: true, Added: 3, Deleted: 1}},
		},
		chat.items[0],
	}
	chat.touchItems()
	a.mirrorActive(chat)
	tt.Frame()
	if !tt.HasText("差异过大") {
		t.Fatalf("truncated diff is silent: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat file main.go"); !ok {
		t.Fatalf("truncated ref lost its chip: %q", tt.Texts())
	}
	if tt.HasText("+0") || tt.HasText("−0") {
		t.Fatalf("truncated ref shows diff counts: %q", tt.Texts())
	}
}

// TestAssistantChangeListFoldKeyboard drives the real widget: the summary
// header takes focus, Enter and Space toggle it, and the stored state
// survives the frame.
func TestAssistantChangeListFoldKeyboard(t *testing.T) {
	var files []chatFileRef
	for i := 1; i <= 8; i++ {
		files = append(files, chatFileRef{Path: fmt.Sprintf("file%d.go", i), Tool: true, Counted: true, Added: 1, Patch: "p"})
	}
	a, tt, _, _ := chatChangeFixture(t, []ChatItem{{ID: "tool:batch", ToolDone: true, ToolOK: true, Files: files}})
	const label = "chat changes as:files"
	if !tt.HasText("改动 8 个文件") {
		t.Fatalf("summary missing: %q", tt.Texts())
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.fileMore["as:files"] {
		t.Fatalf("click did not open: open=%v texts=%q", a.fileMore["as:files"], tt.Texts())
	}
	if _, ok := tt.Find("chat file file1.go"); !ok {
		t.Fatalf("open list lost its rows: %q", tt.Texts())
	}
	if !tt.Focused(label) {
		t.Fatalf("fold header did not take focus: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.fileMore["as:files"] {
		t.Fatalf("Enter did not close: open=%v texts=%q", a.fileMore["as:files"], tt.Texts())
	}
	if _, ok := tt.Find("chat file file1.go"); ok {
		t.Fatalf("closed list drew its rows: %q", tt.Texts())
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if !a.fileMore["as:files"] {
		t.Fatalf("Space did not open: open=%v texts=%q", a.fileMore["as:files"], tt.Texts())
	}
}
