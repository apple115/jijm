package app

import (
	"slices"
	"strings"
	"testing"
	"time"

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

func TestContextSummaryRecognition(t *testing.T) {
	partial, _, _ := strings.Cut(legacyContextSummary, "\n3. Files and Code Sections")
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
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isContextSummary(tc.text, tc.streaming); got != tc.want {
				t.Fatalf("isContextSummary = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestChatDocContextSummaryAndFailureFoldIndependently(t *testing.T) {
	a, svc, chat, _ := newChatDocsHarness(t)
	at := time.Now()
	const failure = "Synthetic command output"
	toolID, err := svc.AppendChatItem(chat.meta.ID, ChatItem{
		Kind: ChatTool, Time: at, ToolName: "Bash", ToolDetail: "false",
		ToolDone: true, ToolSummary: failure,
	})
	if err != nil {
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

	tt := ui.NewTester(a.View, 1100, 960)
	tt.Frame()
	const summary = "上下文摘要"
	tool := "tool failure " + docRowPrefix + toolID
	if _, ok := tt.Find(summary); !ok {
		t.Fatalf("context summary is missing: %q", tt.Texts())
	}
	if _, ok := tt.Find(tool); !ok {
		t.Fatalf("Bash failure card is missing: %q", tt.Texts())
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

	if err := tt.Click(tool); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(failure) || !slices.Contains(tt.Texts(), legacyContextSummary) {
		t.Fatalf("both folds should be open: %q", tt.Texts())
	}

	if err := tt.Click(summary); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("Restore the preview") || !tt.HasText(failure) {
		t.Fatalf("only the failure details should still be visible: %q", tt.Texts())
	}

	if err := tt.Click(tool); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText(failure) {
		t.Fatalf("failure details stayed open: %q", tt.Texts())
	}
}
