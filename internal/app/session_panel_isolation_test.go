package app

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestChatSwitchSavesAndRestoresInspectorPanel switches away from a chat
// whose panel is open on a session tab. The tab must not follow the new
// chat, and returning must restore the saved open state and tab.
func TestChatSwitchSavesAndRestoresInspectorPanel(t *testing.T) {
	a := New("")
	first := a.active()
	second := newChatState("Second conversation", first.meta.ProjectID)
	a.chats = append(a.chats, second)
	a.git.open, a.inspector.tab = true, inspectorTerminal

	a.stashActiveMirror()
	a.loadActiveMirror(second)
	if a.git.open {
		t.Fatal("a new chat inherited the Terminal tab")
	}
	if a.inspector.tab != inspectorGit {
		t.Fatalf("closed panel tab = %d, want Git", a.inspector.tab)
	}
	if !first.panel.remembered || !first.panel.open || first.panel.tab != inspectorTerminal {
		t.Fatalf("leaving chat did not keep its panel: %+v", first.panel)
	}
	if second.panel.remembered || second.panel.open {
		t.Fatalf("new chat's panel = %+v, want an untouched panel", second.panel)
	}

	a.stashActiveMirror()
	if !second.panel.remembered || second.panel.open {
		t.Fatalf("leaving the new chat saved %+v, want a remembered closed panel", second.panel)
	}
	a.loadActiveMirror(first)
	if !a.git.open || a.inspector.tab != inspectorTerminal {
		t.Fatalf("returning chat restored open=%v tab=%d", a.git.open, a.inspector.tab)
	}
}

// TestNewChatInheritsProjectGitFilesPanel covers the first-entry rule for
// the two project-scoped tabs.
func TestNewChatInheritsProjectGitFilesPanel(t *testing.T) {
	for _, tab := range []inspectorTab{inspectorGit, inspectorFiles} {
		t.Run(map[inspectorTab]string{inspectorGit: "git", inspectorFiles: "files"}[tab], func(t *testing.T) {
			a := New("")
			first := a.active()
			first.meta.ProjectID = "project-a"
			second := newChatState("Second conversation", "project-a")
			a.chats = append(a.chats, second)
			a.git.open, a.inspector.tab = true, tab

			a.stashActiveMirror()
			a.loadActiveMirror(second)
			if !a.git.open || a.inspector.tab != tab {
				t.Fatalf("same-project chat did not inherit the %d panel: open=%v tab=%d",
					tab, a.git.open, a.inspector.tab)
			}
		})
	}
}

// TestNewChatSameProjectKeepsSessionTabsClosed makes sure the inheritance
// is limited to Git and Files.
func TestNewChatSameProjectKeepsSessionTabsClosed(t *testing.T) {
	a := New("")
	first := a.active()
	first.meta.ProjectID = "project-a"
	second := newChatState("Second conversation", "project-a")
	a.chats = append(a.chats, second)
	a.git.open, a.inspector.tab = true, inspectorBrowser

	a.stashActiveMirror()
	a.loadActiveMirror(second)
	if a.git.open || a.inspector.tab != inspectorGit {
		t.Fatalf("a session tab followed the new chat: open=%v tab=%d", a.git.open, a.inspector.tab)
	}
}

// TestNewChatCrossProjectClosesInspectorPanel covers the other half of the
// first-entry rule.
func TestNewChatCrossProjectClosesInspectorPanel(t *testing.T) {
	a := New("")
	first := a.active()
	first.meta.ProjectID = "project-a"
	second := newChatState("Second conversation", "project-b")
	a.chats = append(a.chats, second)
	a.git.open, a.inspector.tab = true, inspectorFiles

	a.stashActiveMirror()
	a.loadActiveMirror(second)
	if a.git.open || a.inspector.tab != inspectorGit {
		t.Fatalf("cross-project chat kept the panel: open=%v tab=%d", a.git.open, a.inspector.tab)
	}
	if second.panel.remembered || second.panel.open {
		t.Fatalf("new chat's panel = %+v, want an untouched panel", second.panel)
	}
}

// TestComputerPanelDoesNotAdoptAnotherChatsMirror checks the ownership gate
// on drawing, input and adoption, then returns to the owner and expects the
// live picture again.
func TestComputerPanelDoesNotAdoptAnotherChatsMirror(t *testing.T) {
	a, fake, _ := newComputerPanelHarness(t)
	owner := a.active()
	owner.meta.Title = "Owner conversation"
	a.computerSelectWindowFor(owner.meta.ID, 42)
	fake.emit(computerTestFrame(8, 8, 1))
	a.computerAdoptSharedMirror()
	a.computerSyncFrame()
	if !a.computer.mirroring || a.computer.bitmap == nil || a.computer.frameSeq != 1 {
		t.Fatalf("owner panel did not show the first frame: %+v", &a.computer)
	}

	other := newChatState("Other conversation", owner.meta.ProjectID)
	other.meta.Title = "Other conversation"
	a.chats = append(a.chats, other)
	other.panel = chatPanelState{open: true, tab: inspectorComputer, remembered: true}
	a.stashActiveMirror()
	a.loadActiveMirror(other)
	if a.computer.ownerChatID != owner.meta.ID {
		t.Fatalf("owner = %q, want %q", a.computer.ownerChatID, owner.meta.ID)
	}
	if a.computer.mirroring || a.computer.bitmap != nil {
		t.Fatalf("the new chat kept the old picture: mirroring=%v bitmap=%v",
			a.computer.mirroring, a.computer.bitmap != nil)
	}

	// The manager keeps capturing for the owner. Even with the shared flag
	// forced on, this chat must not draw or forward input.
	a.computer.mirroring = true
	a.computer.viewBox = ui.Rect{W: 100, H: 100}
	a.computer.view = ui.Rect{W: 100, H: 100}
	fake.emit(computerTestFrame(8, 8, 2))
	a.computerSyncFrame()
	if a.computer.bitmap != nil {
		t.Fatal("another chat's frame reached the panel bitmap")
	}
	scroll := ui.InputEvent{Kind: ui.InputScroll, X: 50, Y: 50, DX: 10, DY: 10}
	if a.computerInput(scroll) {
		t.Fatal("another chat's panel accepted input")
	}
	if _, scrolls, _, _ := fake.inputs(); len(scrolls) != 0 {
		t.Fatalf("input reached the owner's window: %+v", scrolls)
	}

	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if !tt.HasText("「" + owner.meta.Title + "」正在镜像") {
		t.Fatalf("owner notice missing: %v", tt.Texts())
	}
	if _, ok := tt.Find("computer mirror"); ok {
		t.Fatal("another chat's mirror was drawn")
	}
	if _, ok := tt.Find("stop computer mirror"); ok {
		t.Fatal("another chat's mirror offered Stop")
	}

	a.stashActiveMirror()
	a.loadActiveMirror(owner)
	a.computerAdoptSharedMirror()
	a.computerSyncFrame()
	if !a.computer.mirroring || a.computer.bitmap == nil || a.computer.frameSeq != 2 {
		t.Fatalf("returning to the owner did not resume frames: %+v", &a.computer)
	}
}

// TestChoosingAWindowTakesComputerOwnership checks that the window list
// stays usable while another chat owns the mirror, and that choosing one
// moves ownership to the chat that chose it.
func TestChoosingAWindowTakesComputerOwnership(t *testing.T) {
	a, fake, _ := newComputerPanelHarness(t)
	owner := a.active()
	other := newChatState("Other conversation", owner.meta.ProjectID)
	a.chats = append(a.chats, other)
	other.panel = chatPanelState{open: true, tab: inspectorComputer, remembered: true}
	a.computerSelectWindowFor(owner.meta.ID, 42)
	a.stashActiveMirror()
	a.loadActiveMirror(other)

	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if !tt.HasText("「" + sidebarChatTitle(owner.meta.Title) + "」正在镜像") {
		t.Fatalf("owner notice missing before the choice: %v", tt.Texts())
	}
	if err := tt.Click("computer window picker"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("computer window 43"); err != nil {
		t.Fatal(err)
	}
	if a.computer.ownerChatID != other.meta.ID {
		t.Fatalf("owner = %q, want the choosing chat %q", a.computer.ownerChatID, other.meta.ID)
	}
	if !a.computer.mirroring {
		t.Fatalf("the choosing chat did not start its mirror: %+v", &a.computer)
	}
	if id, _, _, _ := fake.capture(); id != 43 {
		t.Fatalf("capture window = %d, want 43", id)
	}
	tt.Frame()
	if tt.HasText("「" + owner.meta.Title + "」正在镜像") {
		t.Fatal("the owner notice stayed after the choice")
	}
}

// TestComputerInputRequiresMirrorOwnership keeps a background chat's agent
// from typing into or clicking the shared mirror before it calls mirror.
func TestComputerInputRequiresMirrorOwnership(t *testing.T) {
	a, fake := newComputerToolHarness(t)
	current := a.active()
	other := newChatState("Other conversation", "")
	a.chats = append(a.chats, other)
	ctx := context.Background()

	if _, err := a.computerToolFor(other.meta.ID, "", ctx, "mirror", map[string]any{"window": "42"}); err != nil {
		t.Fatal(err)
	}
	inputs := map[string]map[string]any{
		"click":  {"x": 0.5, "y": 0.5},
		"type":   {"text": "hi"},
		"keys":   {"keys": "enter"},
		"scroll": {"delta_x": 0.1, "delta_y": -0.2},
	}
	for op, args := range inputs {
		_, err := a.computerToolFor(current.meta.ID, other.meta.ID, ctx, op, args)
		if err == nil || !strings.Contains(err.Error(), "call mirror") {
			t.Fatalf("%s: err = %v, want an owner error", op, err)
		}
	}
	clicks, scrolls, types, keys := fake.inputs()
	if len(clicks)+len(scrolls)+len(types)+len(keys) != 0 {
		t.Fatalf("input reached the owner's window: clicks=%+v scrolls=%+v types=%+v keys=%+v",
			clicks, scrolls, types, keys)
	}

	for op, args := range inputs {
		if _, err := a.computerToolFor(other.meta.ID, other.meta.ID, ctx, op, args); err != nil {
			t.Fatalf("%s as owner: %v", op, err)
		}
	}
	clicks, scrolls, types, keys = fake.inputs()
	if len(clicks) != 1 || clicks[0].id != 42 ||
		len(scrolls) != 1 || scrolls[0].id != 42 ||
		len(types) != 1 || types[0] != "hi" ||
		len(keys) != 1 || keys[0].id != 42 {
		t.Fatalf("owner input did not reach the mirror: clicks=%+v scrolls=%+v types=%+v keys=%+v",
			clicks, scrolls, types, keys)
	}
}

// TestBackgroundMirrorRestartUsesItsWindow gives another chat's agent a new
// mirror while a previous window still counts as mirrored, then visits that
// chat and restarts: the restart must ask for the chat's own window.
func TestBackgroundMirrorRestartUsesItsWindow(t *testing.T) {
	a, fake := newComputerToolHarness(t)
	current := a.active()
	other := newChatState("Other conversation", "")
	a.chats = append(a.chats, other)
	ctx := context.Background()

	if _, err := a.computerToolFor(current.meta.ID, "", ctx, "mirror", map[string]any{"window": "42"}); err != nil {
		t.Fatal(err)
	}
	if id, _, _, _ := fake.capture(); id != 42 {
		t.Fatalf("first capture = %d, want 42", id)
	}
	if _, err := a.computerToolFor(other.meta.ID, current.meta.ID, ctx, "mirror", map[string]any{"window": "43"}); err != nil {
		t.Fatal(err)
	}
	if a.computer.ownerChatID != other.meta.ID || a.computer.wantID != 43 || !a.computer.mirroring {
		t.Fatalf("background mirror state = owner %q want %d mirroring %v",
			a.computer.ownerChatID, a.computer.wantID, a.computer.mirroring)
	}

	a.stashActiveMirror()
	a.loadActiveMirror(other)
	a.restartComputerMirror()
	if id, _, _, _ := fake.capture(); id != 43 {
		t.Fatalf("restart captured window %d, want the chat's own 43", id)
	}
	if a.computer.ownerChatID != other.meta.ID {
		t.Fatalf("restart owner = %q, want %q", a.computer.ownerChatID, other.meta.ID)
	}
}

// TestBackgroundMirrorAfterChatDeletionLeavesNoOwner simulates a tool reply
// whose chat is gone by the time the UI post runs.
func TestBackgroundMirrorAfterChatDeletionLeavesNoOwner(t *testing.T) {
	a, _ := newComputerToolHarness(t)
	ghost := "deleted-chat"
	if _, err := a.computerToolFor(ghost, "", context.Background(), "mirror", map[string]any{"window": "42"}); err != nil {
		t.Fatalf("mirror itself should still succeed: %v", err)
	}
	if a.computer.ownerChatID != "" || a.computer.wantID != 0 || a.computer.mirroring {
		t.Fatalf("a deleted chat claimed the mirror: owner=%q want=%d mirroring=%v",
			a.computer.ownerChatID, a.computer.wantID, a.computer.mirroring)
	}
	if a.chatByID(ghost) != nil {
		t.Fatal("the test chat unexpectedly exists")
	}
	if a.git.open {
		t.Fatal("a deleted chat opened the visible panel")
	}
}

// TestComputerOwnerNoticeNeedsARunningMirror keeps a stale owner id from
// labelling the panel "mirroring" after a failed or unfinished Mirror.
func TestComputerOwnerNoticeNeedsARunningMirror(t *testing.T) {
	a, _, _ := newComputerPanelHarness(t)
	owner := a.active()
	other := newChatState("Other conversation", owner.meta.ProjectID)
	a.chats = append(a.chats, other)
	a.activeChatID = other.meta.ID
	a.computer.ownerChatID = owner.meta.ID
	if label := a.computerOtherOwnerLabel(); label != "" {
		t.Fatalf("stale owner labelled the panel %q without a running mirror", label)
	}

	a.computerSelectWindowFor(owner.meta.ID, 42)
	if want := sidebarChatTitle(owner.meta.Title); a.computerOtherOwnerLabel() != want {
		t.Fatalf("running mirror label = %q, want %q", a.computerOtherOwnerLabel(), want)
	}
}

// TestBackgroundComputerMirrorUpdatesOnlyItsChatPanel starts a mirror from
// a background chat's agent. The visible panel must not move, and the
// mirror must be waiting when the person visits that chat.
func TestBackgroundComputerMirrorUpdatesOnlyItsChatPanel(t *testing.T) {
	a, fake := newComputerToolHarness(t)
	current := a.active()
	other := newChatState("Other conversation", "")
	a.chats = append(a.chats, other)
	a.git.open, a.inspector.tab = true, inspectorFiles

	payload, err := a.computerToolFor(other.meta.ID, "", context.Background(), "mirror", map[string]any{"window": "42"})
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := payload["text"].(string); !strings.Contains(text, "Safari · Docs") {
		t.Fatalf("mirror text = %q", text)
	}
	if !a.git.open || a.inspector.tab != inspectorFiles {
		t.Fatalf("a background mirror moved the visible panel: open=%v tab=%d",
			a.git.open, a.inspector.tab)
	}
	if current.panel.remembered || current.panel.open {
		t.Fatalf("the active chat's panel changed: %+v", current.panel)
	}
	want := chatPanelState{open: true, tab: inspectorComputer, remembered: true}
	if other.panel != want {
		t.Fatalf("background chat's panel = %+v, want %+v", other.panel, want)
	}
	if a.computer.ownerChatID != other.meta.ID {
		t.Fatalf("owner = %q, want %q", a.computer.ownerChatID, other.meta.ID)
	}
	a.computerAdoptSharedMirror()
	a.computerSyncFrame()
	if a.computerPanelOwnedByActive() {
		t.Fatal("the active chat claimed the background chat's mirror")
	}
	if a.computer.bitmap != nil {
		t.Fatal("the active chat drew the background chat's mirror")
	}

	a.stashActiveMirror()
	a.loadActiveMirror(other)
	a.computerAdoptSharedMirror()
	fake.emit(computerTestFrame(8, 8, 1))
	a.computerSyncFrame()
	if !a.git.open || a.inspector.tab != inspectorComputer {
		t.Fatalf("visiting the background chat did not open Computer: open=%v tab=%d",
			a.git.open, a.inspector.tab)
	}
	if !a.computer.mirroring || a.computer.bitmap == nil || a.computer.frameSeq != 1 {
		t.Fatalf("visiting the background chat did not show its mirror: %+v", &a.computer)
	}
}

// TestDeletingTheOwnerChatStopsTheComputerMirror checks the forgetChatPanels
// hook that keeps a deleted chat's capture from outliving it.
func TestDeletingTheOwnerChatStopsTheComputerMirror(t *testing.T) {
	a, fake, _ := newComputerPanelHarness(t)
	other := newChatState("Other conversation", "")
	a.chats = append(a.chats, other)
	a.computerSelectWindowFor(other.meta.ID, 42)
	if a.computer.ownerChatID != other.meta.ID || !a.computer.mirroring {
		t.Fatalf("mirror setup = owner %q mirroring %v", a.computer.ownerChatID, a.computer.mirroring)
	}

	a.forgetChatPanels(other)
	if a.computer.ownerChatID != "" || a.computer.mirroring {
		t.Fatalf("deleted owner kept the mirror: owner=%q mirroring=%v",
			a.computer.ownerChatID, a.computer.mirroring)
	}
	if _, _, _, stops := fake.capture(); stops != 1 {
		t.Fatalf("capture stops = %d, want 1", stops)
	}
}

// TestTerminalPanelRebindsAcrossChatSwitch leaves a live terminal on one
// chat, switches to a chat whose panel is closed, and switches back. The
// stream stops with the closed panel and reattaches on return.
func TestTerminalPanelRebindsAcrossChatSwitch(t *testing.T) {
	h := newTerminalHarness(t)
	h.withRuns(workingTerminal("t7", "fix", "claude", "run1"))
	a := h.app
	first := a.active()
	a.selectInspectorTab(inspectorTerminal)
	h.waitFor("first terminal live", func() bool {
		return a.terminal.phase == terminalLive && a.terminal.address == "t7"
	})
	firstConn := h.connFor("t7")

	second := newChatState("Second conversation", first.meta.ProjectID)
	a.chats = append(a.chats, second)
	a.stashActiveMirror()
	a.loadActiveMirror(second)
	if !firstConn.isClosed() {
		t.Fatal("the terminal stream stayed attached to the closed panel")
	}
	if a.git.open {
		t.Fatal("the new chat inherited the Terminal panel")
	}

	a.stashActiveMirror()
	a.loadActiveMirror(first)
	h.waitFor("terminal rebound", func() bool {
		return a.terminal.phase == terminalLive && a.terminal.address == "t7"
	})
	if n := h.attachCount(); n != 2 {
		t.Fatalf("attach calls = %d, want 2", n)
	}
	rebound := h.connFor("t7")

	// A chat whose remembered panel is open on another tab must also stop
	// the previous chat's stream instead of leaving it attached off-screen.
	third := newChatState("Git conversation", first.meta.ProjectID)
	third.panel = chatPanelState{open: true, tab: inspectorGit, remembered: true}
	a.chats = append(a.chats, third)
	a.stashActiveMirror()
	a.loadActiveMirror(third)
	if !rebound.isClosed() {
		t.Fatal("the terminal stayed attached while the panel showed Git")
	}
	if a.terminal.phase != terminalIdle {
		t.Fatalf("terminal phase = %d, want idle", a.terminal.phase)
	}
}

// TestBackgroundBrowserOpenDoesNotMoveVisiblePanel keeps a background
// chat's browser_open on its own panel. The page loads into that chat's own
// tab, never the visible one.
func TestBackgroundBrowserOpenDoesNotMoveVisiblePanel(t *testing.T) {
	settingsFile(t)
	a := New("")
	current := a.active()
	other := newChatState("Other conversation", "")
	a.chats = append(a.chats, other)
	a.git.open, a.inspector.tab = true, inspectorGit

	a.openBrowserURLFor(other.meta.ID, "https://example.com/docs")
	if !a.git.open || a.inspector.tab != inspectorGit {
		t.Fatalf("background browser_open moved the visible panel: open=%v tab=%d",
			a.git.open, a.inspector.tab)
	}
	want := chatPanelState{open: true, tab: inspectorBrowser, remembered: true}
	if other.panel != want {
		t.Fatalf("background chat's panel = %+v, want %+v", other.panel, want)
	}
	if current.panel.remembered || current.panel.open {
		t.Fatalf("the active chat's panel changed: %+v", current.panel)
	}

	a.openBrowserURLFor(current.meta.ID, "https://example.com/now")
	if !a.git.open || a.inspector.tab != inspectorBrowser {
		t.Fatalf("the active chat's browser_open did not open the panel: open=%v tab=%d",
			a.git.open, a.inspector.tab)
	}
}
