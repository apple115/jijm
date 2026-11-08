package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"jijm/internal/hc"
	"jijm/internal/remote"
)

func mobileTestApp(t *testing.T) (*App, *chatState) {
	t.Helper()
	a := New("")
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.chat = c.items
	return a, c
}

type mobileDecision struct {
	permissionID int
	allow        bool
}

type mobileDecideSession struct {
	fakeOrch
	decisions chan mobileDecision
}

func (s *mobileDecideSession) DecidePermission(id int, allow bool) error {
	s.decisions <- mobileDecision{permissionID: id, allow: allow}
	return nil
}

func TestMobileSnapshotMapsState(t *testing.T) {
	a, c := mobileTestApp(t)
	c.meta.Title = "First chat"
	c.meta.ProjectID = "proj-1"
	long := strings.Repeat("字", 130)
	a.appendChatItem(c, ChatItem{ID: "item-1", Kind: ChatAssistant, Text: long})

	second := newChatState("chat 2", "")
	a.chats = append(a.chats, second)
	a.appendChatItem(second, ChatItem{
		ID: "perm-1", Kind: ChatPermission, ToolName: "Bash",
		PermissionID: 9, PermissionState: permissionPending,
	})

	a.runs = []Run{
		{ID: "run-1", Terminal: "t7", Kind: "claude", Project: "proj-1", ChatID: c.meta.ID,
			Host: "local", Name: "worker", Cwd: "/tmp/jijm", State: "live", Status: "working",
			StatusKind: "", StatusMsg: "working", Turn: 3, CreatedMS: 1700000000000, FinishedMS: 0},
		{ID: "run-2", Terminal: "t8", Kind: "codex", State: "finished", Status: "done",
			CreatedMS: 1700000000000, FinishedMS: 1700000001000},
	}
	a.projects = []Project{{ID: "proj-1", Name: "jijm", Machine: "local", Path: "/tmp/jijm"}}

	snapshot := a.Snapshot()
	if snapshot.Version != a.state.Seq {
		t.Fatalf("snapshot version = %d, want state seq %d", snapshot.Version, a.state.Seq)
	}
	if len(snapshot.Chats) != 2 {
		t.Fatalf("chats = %+v", snapshot.Chats)
	}
	first := snapshot.Chats[0]
	if first.ID != c.meta.ID || first.Title != "First chat" || first.ProjectID != "proj-1" || first.ProjectName != "jijm" {
		t.Fatalf("first chat summary = %+v", first)
	}
	if first.UpdatedMS != c.meta.Updated || first.UpdatedMS == 0 {
		t.Fatalf("updated_ms = %d, want %d", first.UpdatedMS, c.meta.Updated)
	}
	wantPreview := string([]rune(long)[:120])
	if first.Preview != wantPreview {
		t.Fatalf("preview length %d, want %d runes", len([]rune(first.Preview)), len([]rune(wantPreview)))
	}
	if first.Status != "running" || first.NeedsApproval {
		t.Fatalf("first chat status = %+v", first)
	}
	if len(first.RunIDs) != 1 || first.RunIDs[0] != "run-1" {
		t.Fatalf("run ids = %v", first.RunIDs)
	}
	blocked := snapshot.Chats[1]
	if !blocked.NeedsApproval || blocked.Status != "blocked" {
		t.Fatalf("blocked chat summary = %+v", blocked)
	}
	if len(snapshot.Runs) != 2 {
		t.Fatalf("runs = %+v", snapshot.Runs)
	}
	run := snapshot.Runs[0]
	if run.ID != "run-1" || run.Terminal != "t7" || run.Kind != "claude" || run.ProjectID != "proj-1" ||
		run.ChatID != c.meta.ID || run.Host != "local" || run.Name != "worker" || run.Cwd != "/tmp/jijm" ||
		run.State != "live" || run.Status != "working" || run.StatusMsg != "working" ||
		run.Turn != 3 || run.CreatedMS != 1700000000000 {
		t.Fatalf("run summary = %+v", run)
	}
	if snapshot.Runs[1].FinishedMS != 1700000001000 {
		t.Fatalf("finished_ms = %d", snapshot.Runs[1].FinishedMS)
	}
	if len(snapshot.Projects) != 1 || snapshot.Projects[0].ID != "proj-1" ||
		snapshot.Projects[0].Name != "jijm" || snapshot.Projects[0].Machine != "local" ||
		snapshot.Projects[0].Path != "/tmp/jijm" {
		t.Fatalf("projects = %+v", snapshot.Projects)
	}
}

func TestMobileChatTruncates(t *testing.T) {
	a, c := mobileTestApp(t)
	for i := 0; i < 210; i++ {
		c.items = append(c.items, ChatItem{ID: fmt.Sprintf("item-%d", i), Kind: ChatUser, Text: "x"})
	}
	c.items[209].Text = strings.Repeat("é", 20000)
	c.items[208].ToolSummary = strings.Repeat("s", 3000)
	c.items[208].Images = []ChatImage{{Name: "photo.png"}}
	c.touchItems()

	snapshot, err := a.Chat(c.meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Items) != 200 || !snapshot.Truncated {
		t.Fatalf("items = %d truncated = %v", len(snapshot.Items), snapshot.Truncated)
	}
	if snapshot.Items[0].ID != "item-10" {
		t.Fatalf("first item = %q", snapshot.Items[0].ID)
	}
	last := snapshot.Items[199]
	if len(last.Text) > 16<<10 || !utf8.ValidString(last.Text) {
		t.Fatalf("text is %d bytes and valid=%v", len(last.Text), utf8.ValidString(last.Text))
	}
	tool := snapshot.Items[198]
	if len(tool.ToolSummary) > 2<<10 {
		t.Fatalf("tool summary is %d bytes", len(tool.ToolSummary))
	}
	if !tool.HasImages {
		t.Fatal("has_images was not set")
	}
	if _, err := a.Chat("missing"); !errors.Is(err, remote.ErrUnknownChat) {
		t.Fatalf("missing chat error = %v", err)
	}
}

func TestMobileResolveApproval(t *testing.T) {
	a, c := mobileTestApp(t)
	session := &mobileDecideSession{decisions: make(chan mobileDecision, 1)}
	c.orch = session
	a.appendChatItem(c, ChatItem{
		ID: "perm-1", Kind: ChatPermission, PermissionID: 7, PermissionState: permissionPending,
	})

	if err := a.ResolveApproval(c.meta.ID, 7, true); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-session.decisions:
		if got.permissionID != 7 || !got.allow {
			t.Fatalf("decision = %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the permission decision never reached the session")
	}
	state, _ := a.permissionCardState(c, "perm-1")
	if state != permissionAllowed {
		t.Fatalf("card state = %q", state)
	}
	if err := a.ResolveApproval(c.meta.ID, 99, true); !errors.Is(err, remote.ErrStale) {
		t.Fatalf("missing permission error = %v", err)
	}
	if err := a.ResolveApproval("missing", 7, true); !errors.Is(err, remote.ErrStale) {
		t.Fatalf("missing chat error = %v", err)
	}

	// A pending card with no sidecar cannot be answered.
	c2 := newChatState("chat 2", "")
	a.chats = append(a.chats, c2)
	a.appendChatItem(c2, ChatItem{
		ID: "perm-2", Kind: ChatPermission, PermissionID: 8, PermissionState: permissionPending,
	})
	if err := a.ResolveApproval(c2.meta.ID, 8, false); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("unsupported error = %v", err)
	}
}

func TestSendToChatLeavesDraftAlone(t *testing.T) {
	a, c := mobileTestApp(t)
	a.draft = "desktop draft"
	a.draftImages = []ChatImage{{Name: "staged.png"}}
	c.draft = "chat draft"
	orch := &fakeOrch{turns: make(chan string, 1)}
	c.orch = orch

	if err := a.sendToChat(c, "hello from phone", nil); err != nil {
		t.Fatal(err)
	}
	if a.draft != "desktop draft" || len(a.draftImages) != 1 || c.draft != "chat draft" {
		t.Fatalf("draft changed: %q %d %q", a.draft, len(a.draftImages), c.draft)
	}
	if len(c.items) != 1 || c.items[0].Kind != ChatUser || c.items[0].Text != "hello from phone" {
		t.Fatalf("items = %+v", c.items)
	}
	if !c.sending {
		t.Fatal("sendToChat did not mark the chat sending")
	}
	select {
	case got := <-orch.turns:
		if got != "hello from phone" {
			t.Fatalf("turn = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the orchestrator never received the remote turn")
	}

	c.sending = true
	if err := a.sendToChat(c, "again", nil); !errors.Is(err, remote.ErrBusy) {
		t.Fatalf("busy error = %v", err)
	}
	c.sending = false

	other := newChatState("chat 2", "")
	a.chats = append(a.chats, other)
	if err := a.sendToChat(other, "no sidecar", nil); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("not ready error = %v", err)
	}

	if err := a.Send("missing", "hi", nil); !errors.Is(err, remote.ErrUnknownChat) {
		t.Fatalf("unknown chat error = %v", err)
	}
}

func TestChatUpdated(t *testing.T) {
	a, c := mobileTestApp(t)
	before := c.meta.Updated
	if before == 0 {
		t.Fatal("a fresh chat has no updated timestamp")
	}
	time.Sleep(2 * time.Millisecond)
	a.appendChatItem(c, ChatItem{ID: "item-1", Kind: ChatUser, Text: "hi"})
	if c.meta.Updated <= before {
		t.Fatalf("updated did not move: %d -> %d", before, c.meta.Updated)
	}

	fresh := newChatState(defaultChatTitle(1), "")
	a.chats = append(a.chats, fresh)
	titleBefore := fresh.meta.Updated
	time.Sleep(2 * time.Millisecond)
	a.deriveChatTitle(fresh, "Fix the login bug")
	if fresh.meta.Title == defaultChatTitle(2) || fresh.meta.Updated <= titleBefore {
		t.Fatalf("title %q updated %d -> %d", fresh.meta.Title, titleBefore, fresh.meta.Updated)
	}

	raw, err := json.Marshal(c.meta)
	if err != nil {
		t.Fatal(err)
	}
	var back Chat
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.Updated != c.meta.Updated {
		t.Fatalf("updated after round trip = %d, want %d", back.Updated, c.meta.Updated)
	}

	store := &chatDocStore{version: 1}
	if _, err := SaveChats(context.Background(), store, []Chat{c.meta}, 1, nil); err != nil {
		t.Fatal(err)
	}
	loaded, _, err := LoadChats(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 || loaded[0].Updated != c.meta.Updated {
		t.Fatalf("loaded = %+v, want updated %d", loaded, c.meta.Updated)
	}

	old := &chatDocStore{
		value: json.RawMessage(`{"chats":[{"id":"1234abcd","title":"old","created":1700000000}]}`),
	}
	loaded, _, err = LoadChats(context.Background(), old)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 || loaded[0].Updated != 1700000000*1000 {
		t.Fatalf("old document did not fall back to created: %+v", loaded)
	}
}

func TestMobileTerminalProjection(t *testing.T) {
	a, _ := mobileTestApp(t)
	a.hc = &hc.Client{}
	a.runs = []Run{{ID: "run-1", Terminal: "t7"}}
	a.outputs["t7"] = &TerminalOutput{Text: "screen", Complete: true, At: time.UnixMilli(1234)}

	got, inFlight := a.Terminal("run-1")
	if got.Text != "screen" || !got.Complete || got.AtMS != 1234 || got.Address != "t7" || inFlight {
		t.Fatalf("terminal = %+v in flight %v", got, inFlight)
	}
	if _, ok := a.Terminal("missing"); ok {
		t.Fatal("unknown run reported a terminal")
	}
	a.outputs["t7"].Text = strings.Repeat("x", 70<<10)
	got, _ = a.Terminal("run-1")
	if len(got.Text) != 64<<10 {
		t.Fatalf("terminal text = %d bytes, want 64 KiB", len(got.Text))
	}

	old := readTerminal
	t.Cleanup(func() { readTerminal = old })
	lines := make(chan int, 1)
	readTerminal = func(_ *hc.Client, _ context.Context, _ string, n int) (hc.ReadResult, error) {
		lines <- n
		return hc.ReadResult{Text: "fresh"}, nil
	}
	a.post = func(fn func()) { fn() }
	a.RequestTerminal("run-1")
	select {
	case n := <-lines:
		if n != historyLines {
			t.Fatalf("terminal read asked for %d lines, want %d", n, historyLines)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RequestTerminal never read the terminal")
	}

	a.hc = nil
	got, _ = a.Terminal("run-1")
	if got.Address != "" {
		t.Fatalf("without hc the terminal has address %q", got.Address)
	}
}
