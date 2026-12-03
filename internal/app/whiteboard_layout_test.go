package app

import (
	"slices"
	"testing"
)

func whiteboardToolKeys(tools []whiteboardTool) []string {
	keys := make([]string, len(tools))
	for i, tool := range tools {
		keys[i] = tool.key()
	}
	return keys
}

func TestWhiteboardLayoutEscPopsOneToolAtATime(t *testing.T) {
	var layout whiteboardLayout
	terminalOne := whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-1", Title: "zsh"}
	fileOne := whiteboardTool{Kind: whiteboardToolFiles, Target: "/code/a.go", Title: "a.go"}
	terminalTwo := whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-2", Title: "logs"}
	for _, tool := range []whiteboardTool{terminalOne, fileOne, terminalTwo} {
		if !layout.openTool(tool) {
			t.Fatalf("open %s failed", tool.key())
		}
	}

	steps := []struct {
		want   []whiteboardTool
		closed whiteboardTool
	}{
		{[]whiteboardTool{terminalOne, fileOne}, terminalTwo},
		{[]whiteboardTool{terminalOne}, fileOne},
		{nil, terminalOne},
	}
	for i, step := range steps {
		closed, ok := layout.closeActive()
		if !ok || closed.key() != step.closed.key() {
			t.Fatalf("step %d closed %q, ok=%v, want %q", i, closed.key(), ok, step.closed.key())
		}
		if got := layout.openTools(); !slices.Equal(got, step.want) {
			t.Fatalf("step %d tools = %v, want %v", i, whiteboardToolKeys(got), whiteboardToolKeys(step.want))
		}
	}
	if got := layout.escape(); got != whiteboardEscapeNone {
		t.Fatalf("empty escape = %v, want none", got)
	}

	if !layout.openTool(terminalOne) || !layout.openTool(fileOne) || !layout.openTool(terminalOne) {
		t.Fatal("reopen tools failed")
	}
	want := []string{fileOne.key(), terminalOne.key()}
	if got := whiteboardToolKeys(layout.openTools()); !slices.Equal(got, want) {
		t.Fatalf("reopened tools = %v, want %v", got, want)
	}
}

func TestWhiteboardLayoutEscRevealsGitThenOlderLightTool(t *testing.T) {
	var layout whiteboardLayout
	layout.resize(1200)
	terminal := whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-1"}
	git := whiteboardTool{Kind: whiteboardToolGit, Target: "repo-jijm"}
	files := whiteboardTool{Kind: whiteboardToolFiles, Target: "/code/a.go"}
	layout.openTool(terminal)
	layout.openTool(git)
	layout.openTool(files)

	if got := whiteboardToolKeys(layout.visibleTools()); !slices.Equal(got, []string{files.key()}) {
		t.Fatalf("visible after file open = %v, want files only", got)
	}
	if got := layout.escape(); got != whiteboardEscapeTool {
		t.Fatalf("first escape = %v, want tool", got)
	}
	if got := whiteboardToolKeys(layout.visibleTools()); !slices.Equal(got, []string{git.key()}) {
		t.Fatalf("visible after first escape = %v, want git", got)
	}
	if got := layout.escape(); got != whiteboardEscapeTool {
		t.Fatalf("second escape = %v, want tool", got)
	}
	if got := whiteboardToolKeys(layout.visibleTools()); !slices.Equal(got, []string{terminal.key()}) {
		t.Fatalf("visible after second escape = %v, want terminal", got)
	}
}

func TestWhiteboardLayoutOnlyNewestLightAboveGit(t *testing.T) {
	var layout whiteboardLayout
	layout.resize(1200)
	terminal := whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-1"}
	git := whiteboardTool{Kind: whiteboardToolGit, Target: "repo-jijm"}
	files := whiteboardTool{Kind: whiteboardToolFiles, Target: "/code/a.go"}
	secondTerminal := whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-2"}
	for _, tool := range []whiteboardTool{terminal, git, files, secondTerminal} {
		layout.openTool(tool)
	}

	steps := []struct {
		want   []whiteboardTool
		closed whiteboardTool
	}{
		{[]whiteboardTool{secondTerminal}, secondTerminal},
		{[]whiteboardTool{files}, files},
		{[]whiteboardTool{git}, git},
	}
	for i, step := range steps {
		if got := whiteboardToolKeys(layout.visibleTools()); !slices.Equal(got, whiteboardToolKeys(step.want)) {
			t.Fatalf("step %d visible = %v, want %v", i, got, whiteboardToolKeys(step.want))
		}
		if got := layout.escape(); got != whiteboardEscapeTool {
			t.Fatalf("step %d escape = %v", i, got)
		}
	}
	if got := whiteboardToolKeys(layout.openTools()); !slices.Equal(got, []string{terminal.key()}) {
		t.Fatalf("remaining tools = %v", got)
	}
}

func TestWhiteboardLayoutNarrowKeepsLastOpenedTool(t *testing.T) {
	var layout whiteboardLayout
	layout.resize(1200)
	terminal := whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-1"}
	files := whiteboardTool{Kind: whiteboardToolFiles, Target: "/code/a.go"}
	layout.openTool(terminal)
	layout.openTool(files)

	if got := whiteboardToolKeys(layout.visibleTools()); !slices.Equal(got, []string{terminal.key(), files.key()}) {
		t.Fatalf("wide visible = %v", got)
	}

	layout.resize(whiteboardNarrowWidth - 1)
	if !layout.narrow() {
		t.Fatal("layout should be narrow")
	}
	if got := whiteboardToolKeys(layout.visibleTools()); !slices.Equal(got, []string{files.key()}) {
		t.Fatalf("narrow visible = %v, want files only", got)
	}
	tool, ok := layout.visibleTool()
	if !ok || tool.key() != files.key() {
		t.Fatalf("narrow focus = %q, ok=%v, want %q", tool.key(), ok, files.key())
	}
	if got := layout.escape(); got != whiteboardEscapeTool {
		t.Fatalf("narrow escape = %v, want tool", got)
	}
	if got := whiteboardToolKeys(layout.visibleTools()); !slices.Equal(got, []string{terminal.key()}) {
		t.Fatalf("after one escape visible = %v, want terminal", got)
	}

	layout.resize(whiteboardNarrowWidth)
	if layout.narrow() {
		t.Fatal("layout should be wide at the threshold")
	}
	if got := whiteboardToolKeys(layout.visibleTools()); !slices.Equal(got, []string{terminal.key()}) {
		t.Fatalf("wide after resize visible = %v", got)
	}
}

func TestWhiteboardLayoutGitHidesLightToolsAndRestoresThem(t *testing.T) {
	var layout whiteboardLayout
	layout.resize(1200)
	terminal := whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-1", Title: "zsh"}
	files := whiteboardTool{Kind: whiteboardToolFiles, Target: "/code/a.go", Title: "a.go"}
	git := whiteboardTool{Kind: whiteboardToolGit, Target: "repo-jijm", Title: "jijm"}
	layout.openTool(terminal)
	layout.openTool(files)
	layout.openTool(git)

	if got, ok := layout.gitTool(); !ok || got.key() != git.key() {
		t.Fatalf("git tool = %q, ok=%v", got.key(), ok)
	}
	if got := whiteboardToolKeys(layout.visibleTools()); !slices.Equal(got, []string{git.key()}) {
		t.Fatalf("git visible = %v, want git only", got)
	}
	want := []string{terminal.key(), files.key(), git.key()}
	if got := whiteboardToolKeys(layout.openTools()); !slices.Equal(got, want) {
		t.Fatalf("open under git = %v, want %v", got, want)
	}

	otherGit := whiteboardTool{Kind: whiteboardToolGit, Target: "repo-other", Title: "other"}
	layout.openTool(otherGit)
	want = []string{terminal.key(), files.key(), otherGit.key()}
	if got := whiteboardToolKeys(layout.openTools()); !slices.Equal(got, want) {
		t.Fatalf("replaced git tools = %v, want %v", got, want)
	}

	if got := layout.escape(); got != whiteboardEscapeTool {
		t.Fatalf("git escape = %v, want tool", got)
	}
	wantTools := []whiteboardTool{terminal, files}
	if got := layout.openTools(); !slices.Equal(got, wantTools) {
		t.Fatalf("restored tools = %v, want %v", whiteboardToolKeys(got), whiteboardToolKeys(wantTools))
	}
	if got := whiteboardToolKeys(layout.visibleTools()); !slices.Equal(got, []string{terminal.key(), files.key()}) {
		t.Fatalf("restored visible = %v", got)
	}
}

func TestWhiteboardLayoutVisitKeepsChatIdentity(t *testing.T) {
	var layout whiteboardLayout
	layout.resize(1200)
	tool := whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-1"}
	layout.openTool(tool)

	if !layout.openVisit("chat-7") {
		t.Fatal("open visit failed")
	}
	if !layout.inVisit() || layout.chatID() != "chat-7" {
		t.Fatalf("visit = %q, inVisit=%v", layout.chatID(), layout.inVisit())
	}
	if len(layout.openTools()) != 0 {
		t.Fatalf("visit kept temporary tools: %v", whiteboardToolKeys(layout.openTools()))
	}
	if !layout.showsBackAction() {
		t.Fatal("visit hides its back action")
	}

	layout.openTool(tool)
	if layout.chatID() != "chat-7" || !layout.inVisit() {
		t.Fatalf("tool changed chat identity to %q", layout.chatID())
	}
	if got := layout.escape(); got != whiteboardEscapeTool {
		t.Fatalf("tool escape = %v, want tool", got)
	}
	if !layout.inVisit() || layout.chatID() != "chat-7" {
		t.Fatalf("closing tool left visit = %q", layout.chatID())
	}
	if got := layout.escape(); got != whiteboardEscapeVisit {
		t.Fatalf("visit escape = %v, want visit", got)
	}
	if layout.inVisit() || layout.chatID() != "" {
		t.Fatalf("visit not closed: %q", layout.chatID())
	}

	layout.openVisit("chat-8")
	layout.openTool(tool)
	if !layout.closeVisit() {
		t.Fatal("close visit failed")
	}
	if len(layout.openTools()) != 0 {
		t.Fatalf("closing visit kept tools: %v", whiteboardToolKeys(layout.openTools()))
	}
}

func TestWhiteboardLayoutBackActionVisibility(t *testing.T) {
	var layout whiteboardLayout
	layout.resize(1200)
	if layout.showsBackAction() {
		t.Fatal("wide main group shows a back action")
	}
	layout.resize(900)
	if layout.showsBackAction() {
		t.Fatal("narrow main group shows a back action without a tool")
	}
	layout.openTool(whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-1"})
	if !layout.showsBackAction() {
		t.Fatal("narrow tool hides its back action")
	}
	layout.resize(1200)
	if layout.showsBackAction() {
		t.Fatal("wide main group with a tool shows a back action")
	}
	layout.openVisit("chat-1")
	if !layout.showsBackAction() {
		t.Fatal("wide visit hides its back action")
	}
	layout.openTool(whiteboardTool{Kind: whiteboardToolFiles, Target: "/code/a.go"})
	if !layout.showsBackAction() {
		t.Fatal("wide visit beside a tool hides its back action")
	}
}

func TestWhiteboardLayoutToolIdentityIsKindAndTarget(t *testing.T) {
	var layout whiteboardLayout
	first := whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-1", Title: "one"}
	renamed := first
	renamed.Title = "renamed"
	if !layout.openTool(first) || !layout.openTool(renamed) {
		t.Fatal("open failed")
	}
	tools := layout.openTools()
	if len(tools) != 1 || tools[0].Title != "renamed" {
		t.Fatalf("same identity tools = %v", tools)
	}
	sameTarget := whiteboardTool{Kind: whiteboardToolFiles, Target: "pty-1"}
	layout.openTool(sameTarget)
	if got := whiteboardToolKeys(layout.openTools()); !slices.Equal(got, []string{renamed.key(), sameTarget.key()}) {
		t.Fatalf("kind did not separate identities: %v", got)
	}
	if !layout.closeTool(first) {
		t.Fatal("close by identity failed")
	}
	if got := layout.openTools(); !slices.Equal(got, []whiteboardTool{sameTarget}) {
		t.Fatalf("close removed wrong tool: %v", whiteboardToolKeys(got))
	}
}

func TestWhiteboardLayoutRejectsToolsWithoutTarget(t *testing.T) {
	var layout whiteboardLayout
	cases := []whiteboardTool{
		{},
		{Kind: whiteboardToolGit},
		{Kind: whiteboardToolTerminal, Target: "  "},
		{Kind: whiteboardToolKind(99), Target: "x"},
	}
	for _, tool := range cases {
		if layout.openTool(tool) {
			t.Fatalf("open accepted %+v", tool)
		}
	}
	if len(layout.openTools()) != 0 {
		t.Fatalf("invalid tools opened: %v", whiteboardToolKeys(layout.openTools()))
	}
	if layout.openVisit("  ") {
		t.Fatal("open visit accepted a blank chat id")
	}
}
