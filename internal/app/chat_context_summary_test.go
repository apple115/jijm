package app

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"jijm/internal/transcript"

	"github.com/egoist/mygo/ui"
)

const legacyContextSummary = `<analysis>
The draft mentions <analysis> and </analysis>.
</analysis>

<summary>
1. Primary Request and Intent

Restore the preview.

2. Key Technical Concepts
3. Files and Code Sections
4. Errors and Fixes
5. Problem Solving
6. All User Messages
7. Pending Tasks
8. Current Work
9. Optional Next Step

Preserve the literal <summary> and </summary> tags in this example.
</summary>`

const compactContextSummary = `This session is being continued from a previous conversation that ran out of context. The summary below covers the earlier portion of the conversation.

<system-reminder>
<tools-used-before-summary>Bash, Edit, Read, Skill</tools-used-before-summary>
</system-reminder>

Summary:
1. Primary Request and Intent

Restore the preview.

2. Key Technical Concepts
3. Files and Code Sections
4. Errors and fixes
5. Problem Solving
6. All user messages
7. Pending Tasks
8. Current Work
9. Optional Next Step

The messages before this summary are the most recent messages from before compaction, kept verbatim.`

func TestContextSummaryRecognition(t *testing.T) {
	partial, _, _ := strings.Cut(legacyContextSummary, "\n3. Files and Code Sections")
	compactPartial, _, _ := strings.Cut(compactContextSummary, "\n3. Files and Code Sections")
	preambleOnly, _, _ := strings.Cut(compactContextSummary, "\n2. Key Technical Concepts")
	cases := []struct {
		name      string
		text      string
		streaming bool
		want      bool
	}{
		{name: "compaction", text: legacyContextSummary, want: true},
		{name: "compaction still streaming", text: partial, streaming: true, want: true},
		{name: "incomplete final reply", text: partial},
		{name: "plain tags", text: "<analysis>Details\n</analysis>\n<summary>Overview</summary>"},
		{name: "code example", text: "```xml\n" + legacyContextSummary + "\n```"},
		{name: "reply after wrapper", text: legacyContextSummary + "\nThe preview is ready."},
		{name: "missing sections", text: strings.Replace(legacyContextSummary, "\n4. Errors and Fixes", "", 1)},
		{name: "compaction record", text: compactContextSummary, want: true},
		{name: "compaction record still streaming", text: compactPartial, streaming: true, want: true},
		{name: "preamble without sections", text: preambleOnly},
		{name: "record missing sections", text: strings.Replace(compactContextSummary, "\n6. All user messages", "", 1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isContextSummary(tc.text, tc.streaming); got != tc.want {
				t.Fatalf("isContextSummary = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHistoryItemsFoldCompactionRecord(t *testing.T) {
	got := historyItems([]transcript.Item{
		{UUID: "c1", Role: "user", Text: compactContextSummary, CompactSummary: true},
		{UUID: "u1", Role: "user", Text: "hello"},
	})
	if len(got) != 2 {
		t.Fatalf("items %+v", got)
	}
	if got[0].Kind != ChatAssistant || got[0].Text != compactContextSummary {
		t.Fatalf("compaction record should be a machine row: %+v", got[0])
	}
	if got[1].Kind != ChatUser || got[1].Text != "hello" {
		t.Fatalf("person's message changed: %+v", got[1])
	}
}

func TestBotRowKindFoldsCompactionRecord(t *testing.T) {
	a, _, _, _ := newChatDocsHarness(t)
	for _, kind := range []ChatKind{ChatAssistant, ChatUser} {
		row := chatRow{item: ChatItem{Kind: kind, Text: compactContextSummary}}
		if got := a.botRowKindOf(row); got != botRowSystem {
			t.Fatalf("%s row kind = %v, want system", kind, got)
		}
	}
	if got := a.botRowKindOf(chatRow{item: ChatItem{Kind: ChatUser, Text: "hello"}}); got != botRowOutgoing {
		t.Fatalf("person's message row kind = %v, want outgoing", got)
	}
}

func TestBotRowKindFoldsStreamingDraft(t *testing.T) {
	a, _, chat, _ := newChatDocsHarness(t)
	partial, _, _ := strings.Cut(legacyContextSummary, "\n3. Files and Code Sections")
	row := chatRow{item: ChatItem{ID: "as:live", Kind: ChatAssistant, Text: partial}}
	if got := a.botRowKindOf(row); got != botRowIncoming {
		t.Fatalf("a draft that never completes is a reply: got %v", got)
	}
	chat.stream = &chatStream{live: map[string]bool{"as:live": true}}
	if got := a.botRowKindOf(row); got != botRowSystem {
		t.Fatalf("streaming draft row kind = %v, want system", got)
	}
}

func TestLiveCompactionRecordFolds(t *testing.T) {
	a, _, chat, _ := newChatDocsHarness(t)
	raw, err := json.Marshal(map[string]any{
		"type":             "user",
		"uuid":             "compact-1",
		"isCompactSummary": true,
		"message":          map[string]any{"role": "user", "content": compactContextSummary},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.applySDKFor(chat, raw)
	if len(chat.items) != 1 {
		t.Fatalf("rows %+v", chat.items)
	}
	if chat.items[0].Kind != ChatAssistant || chat.items[0].Text != compactContextSummary {
		t.Fatalf("live compaction record %+v", chat.items[0])
	}
	tt := ui.NewTester(a.View, float32(1100), float32(960))
	tt.Frame()
	if _, ok := tt.Find("上下文摘要"); !ok {
		t.Fatalf("context summary is missing: %q", tt.Texts())
	}
	if tt.HasText("Restore the preview") {
		t.Fatalf("the record is visible before opening the fold: %q", tt.Texts())
	}
}

func TestChatDocOldCompactionUserRowFolds(t *testing.T) {
	a, svc, chat, _ := newChatDocsHarness(t)
	if _, err := svc.AppendChatItem(chat.meta.ID, ChatItem{
		Kind: ChatUser, Time: time.Now(), Text: compactContextSummary,
	}); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	a.replayChatDocHistory(chat)
	waitChatDocPost(t, posted)

	tt := ui.NewTester(a.View, float32(1100), float32(960))
	tt.Frame()
	if _, ok := tt.Find("上下文摘要"); !ok {
		t.Fatalf("context summary is missing: %q", tt.Texts())
	}
	if tt.HasText("Restore the preview") {
		t.Fatalf("the record is visible before opening the fold: %q", tt.Texts())
	}
	if err := tt.Click("上下文摘要"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !slices.Contains(tt.Texts(), compactContextSummary) {
		t.Fatalf("opening the summary should show its verbatim text: %q", tt.Texts())
	}
}

func TestChatDocContextSummaryAndFailureFoldIndependently(t *testing.T) {
	a, svc, chat, _ := newChatDocsHarness(t)
	at := time.Now()
	const failure = "Synthetic command output"
	if _, err := svc.AppendChatItem(chat.meta.ID, ChatItem{
		Kind: ChatTool, Time: at, ToolName: "Bash", ToolDetail: "false",
		ToolDone: true, ToolSummary: failure,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem(chat.meta.ID, ChatItem{
		Kind: ChatAssistant, Time: at.Add(time.Second), Text: legacyContextSummary,
	}); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	a.replayChatDocHistory(chat)
	waitChatDocPost(t, posted)

	tt := ui.NewTester(a.View, float32(1100), float32(960))
	tt.Frame()
	const summary = "上下文摘要"
	proc := "turn process 执行过程 1 步 · 1 项失败"
	if _, ok := tt.Find(summary); !ok {
		t.Fatalf("context summary is missing: %q", tt.Texts())
	}
	if _, ok := tt.Find(proc); !ok {
		t.Fatalf("Bash process header is missing: %q", tt.Texts())
	}
	if tt.HasText("Restore the preview") || tt.HasText(failure) {
		t.Fatalf("details are visible before opening either fold: %q", tt.Texts())
	}

	if err := tt.Click(summary); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !slices.Contains(tt.Texts(), legacyContextSummary) || tt.HasText(failure) {
		t.Fatalf("opening the summary should show just its verbatim text: %q", tt.Texts())
	}

	if err := tt.Click(proc); err != nil {
		t.Fatal(err)
	}
	tt.Advance(320 * time.Millisecond)
	if !tt.HasText(failure) {
		t.Fatalf("opening the process card should show its output: %q", tt.Texts())
	}

	tt.Key(0, ui.KeyEscape)
	tt.Advance(320 * time.Millisecond)
	if tt.HasText(failure) {
		t.Fatalf("process card stayed open: %q", tt.Texts())
	}
	if !slices.Contains(tt.Texts(), legacyContextSummary) {
		t.Fatalf("closing the process card also closed the summary: %q", tt.Texts())
	}

	if err := tt.Click(summary); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if slices.Contains(tt.Texts(), legacyContextSummary) || tt.HasText(failure) {
		t.Fatalf("summary stayed open after its own click: %q", tt.Texts())
	}
}
