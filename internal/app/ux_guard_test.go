package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestFilesDirtyDiscardAsksBeforeLosingWork is the Files editor's guard:
// the trash control asks before a dirty buffer disappears, cancel keeps
// the draft, and only the confirmed danger action reloads the document.
func TestFilesDirtyDiscardAsksBeforeLosingWork(t *testing.T) {
	a := filesWorkspaceFixture()
	tt := ui.NewTester(a.View, 1280, 800)
	if err := tt.Click("files editor"); err != nil {
		t.Fatal(err)
	}
	tt.Type("// draft\n")
	tt.Frame()
	if !a.files.workspace.dirty() {
		t.Fatal("typing did not dirty the document")
	}
	draft := a.files.workspace.document.text

	if err := tt.Click("discard file"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.files.workspace.document.text != draft {
		t.Fatal("the discard destroyed the draft before confirmation")
	}
	if !tt.HasText("丢弃未保存的修改？") {
		t.Fatalf("a dirty discard did not ask: %q", tt.Texts())
	}
	info, ok := tt.Access("cancel file discard")
	if !ok || !info.Focused {
		t.Fatalf("cancel is not focused first: %+v", info)
	}

	if err := tt.Click("cancel file discard"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.files.workspace.document.text != draft || !tt.HasText("files unsaved") {
		t.Fatal("cancel lost the draft")
	}

	if err := tt.Click("discard file"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("confirm file discard"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.files.workspace.dirty() {
		t.Fatal("the confirmed discard kept the draft")
	}
}

// TestFilesCleanDiscardDoesNotAsk keeps the confirmation for work that
// exists: a clean document reloads without a question.
func TestFilesCleanDiscardDoesNotAsk(t *testing.T) {
	a := filesWorkspaceFixture()
	a.requestFilesDiscard()
	if a.files.workspace.discardPrompt != nil {
		t.Fatalf("a clean document was asked about: %+v", a.files.workspace.discardPrompt)
	}
	tt := ui.NewTester(a.View, 1280, 800)
	tt.Frame()
	if tt.HasText("丢弃未保存的修改？") {
		t.Fatal("a clean document showed the discard question")
	}
}

// TestWorkerConfirmUsesSharedDangerActions replaces the old icon-only
// inline row: the confirmation names 取消 and the danger verb, and the
// neutral cancel takes the initial focus.
func TestWorkerConfirmUsesSharedDangerActions(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, _, _ := workerTestApp(t, term)
	tt := ui.NewTester(a.View, 1200, 800)
	if err := tt.Click("run card fix-auth"); err != nil {
		t.Fatal(err)
	}
	// The card's panel opens with an animation; its controls have no
	// visible area until it settles.
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if err := tt.Click("more worker actions"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("结束 worker…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("结束") || !tt.HasText("取消") {
		t.Fatalf("kill confirmation is not labeled: %q", tt.Texts())
	}
	info, ok := tt.Access("cancel worker action")
	if !ok || !info.Focused {
		t.Fatalf("cancel is not focused first: %+v", info)
	}
	if err := tt.Click("cancel worker action"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.worker.confirm.runID != "" {
		t.Fatalf("cancel left the confirmation open: %+v", a.worker.confirm)
	}

	a.runs[0].State = "finished"
	tt.Frame()
	if err := tt.Click("more worker actions"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("移除 worker…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("移除") || !tt.HasText("取消") {
		t.Fatalf("remove confirmation is not labeled: %q", tt.Texts())
	}
}

// TestInspectorWindowShortcuts reaches the inspector from the window:
// Cmd+1 through Cmd+7 select a tab, opening the column when it is closed,
// and Cmd+Shift+I toggles it.
func TestInspectorWindowShortcuts(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "one", Path: "/fixture/one"}}
	a.projectsLoaded = true
	a.selectedProjectID = "p1"
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	if a.git.open {
		t.Fatal("the inspector should start closed")
	}

	tt.Key(ui.Cmd, ui.Key3)
	if !a.git.open || a.inspector.tab != inspectorFiles {
		t.Fatalf("Cmd+3: open=%v tab=%v", a.git.open, a.inspector.tab)
	}
	tt.Frame()
	if !tt.HasText("files panel") {
		t.Fatalf("the Files tab did not render: %q", tt.Texts())
	}

	tt.Key(ui.Cmd, ui.Key6)
	if a.inspector.tab != inspectorCapabilities {
		t.Fatalf("Cmd+6 tab = %v", a.inspector.tab)
	}
	tt.Frame()

	tt.Key(ui.Cmd, ui.Key7)
	if a.inspector.tab != inspectorMemory {
		t.Fatalf("Cmd+7 tab = %v", a.inspector.tab)
	}
	tt.Frame()
	if !tt.HasText("项目记忆") {
		t.Fatalf("the Memory tab did not render: %q", tt.Texts())
	}

	tt.Key(ui.Cmd|ui.Shift, ui.KeyI)
	if a.git.open {
		t.Fatal("Cmd+Shift+I did not close the inspector")
	}
	tt.Frame()
	tt.Key(ui.Cmd|ui.Shift, ui.KeyI)
	if !a.git.open || a.inspector.tab != inspectorGit {
		t.Fatalf("Cmd+Shift+I did not reopen on Git: open=%v tab=%v", a.git.open, a.inspector.tab)
	}
	tt.Frame()

	tt.Key(ui.Cmd, ui.Key2)
	if a.inspector.tab != inspectorTerminal {
		t.Fatalf("Cmd+2 tab = %v", a.inspector.tab)
	}
}

// TestFilesDisabledControlsExplainThemselves gives the dimmed Save and
// Discard a tooltip that survives their disabled state.
func TestFilesDisabledControlsExplainThemselves(t *testing.T) {
	a := filesWorkspaceFixture()
	tt := ui.NewTester(a.View, 1280, 800)
	tt.Frame()
	for _, tc := range []struct{ label, want string }{
		{"save file", "没有未保存的修改"},
		{"discard file", "没有可丢弃的修改"},
	} {
		r, ok := tt.Find(tc.label)
		if !ok {
			t.Fatalf("no %q in %q", tc.label, tt.Texts())
		}
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Advance(700 * time.Millisecond)
		tt.Frame()
		if !tt.HasText(tc.want) {
			t.Errorf("%s tooltip is missing %q: %q", tc.label, tc.want, tt.Texts())
		}
	}
}
