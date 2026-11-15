package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"jijm/internal/claude"
	"jijm/internal/doc"
	"jijm/internal/hc"
)

func TestPermissionModeLabelMapping(t *testing.T) {
	labels := permissionModeLabels()
	if len(labels) != len(permissionModeChoices) {
		t.Fatalf("labels %q for %q", labels, permissionModeChoices)
	}
	for i, choice := range permissionModeChoices {
		if labels[i] != permissionModeName(choice) {
			t.Fatalf("label %d = %q, want %q", i, labels[i], permissionModeName(choice))
		}
		value, ok := permissionModeValue(labels[i])
		if !ok || value != choice {
			t.Fatalf("label %q resolved to %q, %v; want %q", labels[i], value, ok, choice)
		}
	}
	for _, label := range []string{"", "bypassPermissions", "仅hc", "询问 ", "unknown"} {
		if value, ok := permissionModeValue(label); ok {
			t.Fatalf("unknown label %q resolved to %q", label, value)
		}
	}
}

type permissionModeCall struct {
	mode string
	seq  int
}

type permissionDecisionCall struct {
	requestID int
	allow     bool
}

type permissionSession struct {
	fakeOrch
	modes     chan permissionModeCall
	decisions chan permissionDecisionCall
	messages  chan claude.Message
	modeErr   error
	decideErr error
}

func (s *permissionSession) SetPermissionMode(mode string, requestID int) error {
	if s.modes != nil {
		s.modes <- permissionModeCall{mode, requestID}
	}
	return s.modeErr
}

func (s *permissionSession) DecidePermission(requestID int, allow bool) error {
	if s.decisions != nil {
		s.decisions <- permissionDecisionCall{requestID, allow}
	}
	return s.decideErr
}

func (s *permissionSession) Events() <-chan claude.Message { return s.messages }

func waitPermissionMode(t *testing.T, calls <-chan permissionModeCall) permissionModeCall {
	t.Helper()
	select {
	case call := <-calls:
		return call
	case <-time.After(5 * time.Second):
		t.Fatal("permission mode write missing")
		return permissionModeCall{}
	}
}

func waitPermissionDecision(t *testing.T, calls <-chan permissionDecisionCall) permissionDecisionCall {
	t.Helper()
	select {
	case call := <-calls:
		return call
	case <-time.After(5 * time.Second):
		t.Fatal("permission decision write missing")
		return permissionDecisionCall{}
	}
}

func TestPermissionModePersistsPerChatAndResolvesDefaults(t *testing.T) {
	waitSettings()
	settingsFile(t)
	a := New("")
	first := a.active()
	second := newChatState("second", "")
	a.chats = append(a.chats, second)
	a.setChatPermissionMode(first, "plan")
	a.setChatPermissionMode(second, "acceptEdits")
	store := &chatDocStore{}
	if _, err := SaveChats(context.Background(), store, a.chatMetas(), 0, nil); err != nil {
		t.Fatal(err)
	}
	chats, _, err := LoadChats(context.Background(), store)
	if err != nil || len(chats) != 2 || chats[0].Mode != "plan" || chats[1].Mode != "acceptEdits" {
		t.Fatalf("saved %+v: %v", chats, err)
	}
	if permissionModeForChat(chats[0]) != "plan" || permissionModeName(chats[1].Mode) != "自动编辑" {
		t.Fatal("mode did not survive the document")
	}

	// An old document, or one this build does not understand, keeps dontAsk.
	for _, stored := range []string{"", "bypassPermissions", "nonsense"} {
		if got := permissionModeForChat(Chat{Mode: stored}); got != "dontAsk" {
			t.Fatalf("%q resolved to %q", stored, got)
		}
	}
	if permissionModeName("dontAsk") != "仅 hc" || permissionModeName("default") != "询问" ||
		permissionModeName("plan") != "计划" || permissionModeName("auto") != "自动" {
		t.Fatal("mode labels changed")
	}

	a.setChatPermissionMode(first, "bypassPermissions")
	if first.meta.Mode != "plan" {
		t.Fatalf("invalid mode persisted: %q", first.meta.Mode)
	}
	a.setChatPermissionMode(first, "dontAsk")
	if first.meta.Mode != "dontAsk" || !strings.Contains(permissionModeDescription("dontAsk"), "直接拒绝") {
		t.Fatal("default mode did not persist")
	}
}

func TestPermissionModeRuntimeChangeAcksAndDoesNotRestart(t *testing.T) {
	a := New("")
	c := a.active()
	s := &permissionSession{modes: make(chan permissionModeCall, 3)}
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	c.orch, c.generation = s, 4
	a.mirrorActive(c)
	a.setChatPermissionMode(c, "acceptEdits")
	first := waitPermissionMode(t, s.modes)
	if first.mode != "acceptEdits" || !c.modePending {
		t.Fatalf("write %+v pending=%v", first, c.modePending)
	}
	if c.orch != s || c.generation != 4 {
		t.Fatal("runtime mode change restarted the sidecar")
	}
	// An old acknowledgement cannot clear a newer request.
	a.onClaudeFor(c, claude.Message{Type: "permission_mode", RequestID: first.seq + 1, Mode: "plan"})
	if !c.modePending {
		t.Fatal("stale ack cleared pending")
	}
	a.onClaudeFor(c, claude.Message{Type: "permission_mode", RequestID: first.seq, Mode: "acceptEdits"})
	if c.modePending || c.modeError != "" || c.generation != 4 {
		t.Fatal("matching ack did not settle")
	}

	a.setChatPermissionMode(c, "auto")
	second := waitPermissionMode(t, s.modes)
	a.onClaudeFor(c, claude.Message{Type: "error", Scope: "set_permission_mode", RequestID: second.seq, Error: "mode rejected"})
	if c.modePending || c.modeError != "mode rejected" || c.orch != s {
		t.Fatalf("scoped failure %+v", c)
	}
	// A pipe failure surfaces without pretending the mode was applied.
	failed := &permissionSession{modes: make(chan permissionModeCall, 1), modeErr: errors.New("write failed")}
	c.orch = failed
	a.setChatPermissionMode(c, "plan")
	waitPermissionMode(t, failed.modes)
	waitCallback(t, posted)
	if c.modePending || !strings.Contains(c.modeError, "write failed") {
		t.Fatalf("write failure state %+v", c)
	}
}

func TestPermissionModeStartUsesChatSelectionAndAppliesLateChange(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	gate := make(chan struct{})
	session := &permissionSession{modes: make(chan permissionModeCall, 1)}
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		<-gate
		return session, nil
	}
	a := New("")
	a.runCtx = context.Background()
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	c := a.active()
	c.meta.Mode = "plan"
	a.startChatOrchestrator(c)
	opts := waitOptions(t, started)
	if opts.PermissionMode != "plan" {
		t.Fatalf("start options %+v", opts)
	}
	// The choice arrives through the host backend, as a remote chip does,
	// while startSidecar is still inside the gate.
	if err := a.SetChatPermission(c.meta.ID, "auto"); err != nil {
		t.Fatal(err)
	}
	close(gate)
	waitCallback(t, posted)
	late := waitPermissionMode(t, session.modes)
	if late.mode != "auto" || c.generation != 1 {
		t.Fatalf("late change %+v generation=%d", late, c.generation)
	}
}

// TestAdoptedDocumentModeReachesTheLiveSidecar covers the reconcile
// fallback: when a workspace read brings a new mode for a chat that is
// already running, the sidecar receives set_permission_mode instead of
// keeping its old mode until a restart.
func TestAdoptedDocumentModeReachesTheLiveSidecar(t *testing.T) {
	a := New("")
	c := a.active()
	s := &permissionSession{modes: make(chan permissionModeCall, 1)}
	c.orch, c.generation = s, 2
	a.mirrorActive(c)

	sent := Chat{ID: c.meta.ID, Title: c.meta.Title, Mode: "dontAsk"}
	c.meta = sent
	merged := sent
	merged.Mode = "plan"
	a.adoptChatMetas([]Chat{merged}, []Chat{sent})

	call := waitPermissionMode(t, s.modes)
	if call.mode != "plan" || c.meta.Mode != "plan" || c.orch != s {
		t.Fatalf("adopted mode %+v chat=%+v", call, c.meta)
	}
}

// permissionSyncFixture installs one live local chat and returns the posted
// UI callbacks, so a test can drive a document sync through the app without a
// real window.
func permissionSyncFixture(t *testing.T, svc *localDocsService) (*App, *chatState, *permissionSession, chan func()) {
	t.Helper()
	const chatID = "6dbdea9f"
	seed := mustWorkspaceOpForTest(t, "seed-device", 1, "chat.upsert", map[string]any{
		"id": chatID, "title": "synced", "updated_at": int64(1000),
	})
	if err := svc.SyncApply(syncWorkspaceDoc, []doc.Op{seed}); err != nil {
		t.Fatalf("seed chat: %v", err)
	}

	a := New("")
	a.localDocs = svc
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	chats, version, err := LoadChats(context.Background(), svc)
	if err != nil {
		t.Fatalf("LoadChats: %v", err)
	}
	var c *chatState
	for _, meta := range chats {
		if meta.ID == chatID {
			c = &chatState{meta: meta}
			break
		}
	}
	if c == nil {
		t.Fatalf("chat %s missing from %+v", chatID, chats)
	}
	c.list.FollowEnd = true
	a.chats = []*chatState{c}
	a.activeChatID = chatID
	a.chat = c.items
	a.chatsLoaded = true
	a.chatsVersion = version
	a.chatsBaseline = cloneChats(chats)
	s := &permissionSession{modes: make(chan permissionModeCall, 8)}
	c.orch, c.generation = s, 2
	a.mirrorActive(c)
	return a, c, s, posted
}

// TestWorkspaceSyncAppliesModeToLiveSidecarWithoutReconcile locks in the
// document hook: a mode changed by another replica reaches an already running
// sidecar as soon as the batch applies, not on the next 30s tick.
func TestWorkspaceSyncAppliesModeToLiveSidecarWithoutReconcile(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	a, c, session, posted := permissionSyncFixture(t, svc)
	svc.setDocumentChangeHook(a.onLocalDocumentChanged)

	op := mustWorkspaceOpForTest(t, "e6963910f70c6a91", 1, "chat.upsert", map[string]any{
		"id": c.meta.ID, "mode": "auto",
	})
	if err := svc.SyncApply(syncWorkspaceDoc, []doc.Op{op}); err != nil {
		t.Fatalf("SyncApply: %v", err)
	}
	waitPosted(t, posted, func() bool { return len(session.modes) > 0 })
	call := <-session.modes
	if call.mode != "auto" || c.meta.Mode != "auto" {
		t.Fatalf("sidecar mode = %q, chat mode = %q; want auto without a reconcile tick", call.mode, c.meta.Mode)
	}
}

// TestSyncedChatModeReachesLiveSidecarOnNextReconcile is the host's document
// fallback: one chat.upsert mode change arrives through sync while hc cannot
// answer terminal.list (the headless case), and the next reconcile pass still
// reads the workspace and writes the mode to the live sidecar.
func TestSyncedChatModeReachesLiveSidecarOnNextReconcile(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	a, c, session, posted := permissionSyncFixture(t, svc)
	// No document hook here: this test isolates the periodic reconcile.
	a.hc = &hc.Client{}

	op := mustWorkspaceOpForTest(t, "e6963910f70c6a91", 1, "chat.upsert", map[string]any{
		"id": c.meta.ID, "mode": "auto",
	})
	if err := svc.SyncApply(syncWorkspaceDoc, []doc.Op{op}); err != nil {
		t.Fatalf("SyncApply: %v", err)
	}
	a.reconcileTick(context.Background())
	waitPosted(t, posted, func() bool { return len(session.modes) > 0 })
	call := <-session.modes
	if call.mode != "auto" || c.meta.Mode != "auto" {
		t.Fatalf("sidecar mode = %q, chat mode = %q; want auto after the reconcile pass", call.mode, c.meta.Mode)
	}
}

// TestRemotePermissionModeWaitsForOnlineLinkAndAcksOnce covers the desktop
// half: an offline link leaves pending set, coming online delivers exactly
// once, the host's matching settings response clears it, and repeated
// reconciles do not resend an already acknowledged mode.
func TestRemotePermissionModeWaitsForOnlineLinkAndAcksOnce(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.backend.mu.Lock()
	f.backend.chatSettings.Mode = "auto"
	f.backend.mu.Unlock()

	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOffline
		f.app.setChatPermissionMode(f.app.chatByID(f.chatID), "auto")
	})
	if calls := f.backend.permissionCalls(); len(calls) != 0 {
		t.Fatalf("an offline link sent %v", calls)
	}
	var pending bool
	var ack string
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		pending, ack = c.modePending, c.modeAck
	})
	if !pending || ack != "" {
		t.Fatalf("offline choice pending=%v ack=%q, want pending with no acknowledgement", pending, ack)
	}

	f.ui.do(t, func() {
		f.app.remoteChatLink().state = remoteChatOnline
		f.app.flushRemoteChatPermissionModes()
	})
	waitFor(t, "the retried permission mode at the host", 10*time.Second, func() bool {
		return len(f.backend.permissionCalls()) == 1
	})
	if got := f.backend.permissionCalls()[0]; got != "auto" {
		t.Fatalf("retried chat.set_permission = %q, want auto", got)
	}
	waitFor(t, "the matching acknowledgement to clear pending", 10*time.Second, func() bool {
		var ok bool
		f.ui.do(t, func() {
			c := f.app.chatByID(f.chatID)
			ok = !c.modePending && c.modeAck == "auto"
		})
		return ok
	})

	// A reconcile after the ack is a no-op, even if a stray pending marker
	// appears for the same mode.
	f.ui.do(t, func() { f.app.chatByID(f.chatID).modePending = true })
	f.ui.do(t, func() {
		for i := 0; i < 3; i++ {
			f.app.flushRemoteChatPermissionModes()
		}
	})
	if calls := f.backend.permissionCalls(); len(calls) != 1 {
		t.Fatalf("an acknowledged mode was resent: %v", calls)
	}
	var settled bool
	f.ui.do(t, func() { settled = !f.app.chatByID(f.chatID).modePending })
	if !settled {
		t.Fatal("the matching acknowledged mode did not clear pending")
	}
}

func TestPermissionRequestAppendsOneCardAndNotifiesBackgroundChat(t *testing.T) {
	a := New("")
	c := a.active()
	input := json.RawMessage(`{"command":"go test ./..."}`)
	a.onClaudeFor(c, claude.Message{
		Type: "permission_request", RequestID: 4, ToolName: "Bash", Input: input,
		Prompt: "Claude wants to run go test", DecisionReason: "not pre-approved", BlockedPath: "/tmp/out.log",
	})
	if len(c.items) != 1 || c.items[0].Kind != ChatPermission || c.items[0].PermissionID != 4 {
		t.Fatalf("card %+v", c.items)
	}
	card := c.items[0]
	if card.ToolName != "Bash" || card.ToolDetail != "go test ./..." ||
		card.PermissionState != permissionPending || !strings.Contains(card.PermissionNote, "not pre-approved") {
		t.Fatalf("card fields %+v", card)
	}
	a.onClaudeFor(c, claude.Message{Type: "permission_request", RequestID: 4, ToolName: "Bash", Input: input})
	if len(c.items) != 1 {
		t.Fatal("duplicate request appended another card")
	}

	for _, tc := range []struct {
		id, tool, input, detail string
	}{
		{"5", "Edit", `{"file_path":"internal/app/view.go","old_string":"a"}`, "internal/app/view.go"},
		{"6", "Grep", `{"pattern":"TODO","path":"internal"}`, "TODO · internal"},
		{"7", "WebFetch", `{"url":"https://example.com/x"}`, "https://example.com/x"},
		{"8", "CustomTool", `{"b":2,"a":1}`, `{"a":1,"b":2}`},
	} {
		a.onClaudeFor(c, claude.Message{Type: "permission_request", RequestID: int(tc.id[0] - '0'), ToolName: tc.tool, Input: json.RawMessage(tc.input)})
	}
	if got := c.items[1].ToolDetail; got != "internal/app/view.go" {
		t.Fatalf("edit detail %q", got)
	}
	if got := c.items[2].ToolDetail; got != "TODO · internal" {
		t.Fatalf("grep detail %q", got)
	}
	if got := c.items[3].ToolDetail; got != "https://example.com/x" {
		t.Fatalf("fetch detail %q", got)
	}
	if got := c.items[4].ToolDetail; got != `{"a":1,"b":2}` && got != `{"b":2,"a":1}` {
		t.Fatalf("json detail %q", got)
	}

	background := newChatState("background", "")
	a.chats = append(a.chats, background)
	a.selectChat(background.meta.ID)
	a.onClaudeFor(c, claude.Message{Type: "permission_request", RequestID: 9, ToolName: "Read", Input: json.RawMessage(`{"file_path":"a.go"}`)})
	if len(a.notices) == 0 || !strings.Contains(a.notices[len(a.notices)-1].text, "Claude 请求权限：Read") {
		t.Fatalf("background notification %+v", a.notices)
	}
}

func TestPermissionRequestDedupesPerGenerationNotAcrossRestarts(t *testing.T) {
	a := New("")
	c := a.active()
	a.onClaudeFor(c, claude.Message{Type: "permission_request", RequestID: 1, ToolName: "Bash", Input: json.RawMessage(`{"command":"one"}`)})
	a.onClaudeFor(c, claude.Message{Type: "permission_request", RequestID: 1, ToolName: "Bash", Input: json.RawMessage(`{"command":"one"}`)})
	if len(c.items) != 1 {
		t.Fatal("duplicate request in one generation appended twice")
	}
	a.expirePermissionCardsFor(c)
	c.generation++
	a.onClaudeFor(c, claude.Message{Type: "permission_request", RequestID: 1, ToolName: "Bash", Input: json.RawMessage(`{"command":"two"}`)})
	if len(c.items) != 2 || c.items[0].PermissionState != permissionExpired || c.items[1].PermissionState != permissionPending {
		t.Fatalf("reused id after restart: %+v", c.items)
	}
	if c.items[0].ID == c.items[1].ID {
		t.Fatal("generation-scoped card ids collide")
	}
}

func TestPermissionCardRendersAndSettles(t *testing.T) {
	a, chat, tt := composerFixture(t)
	session := &permissionSession{decisions: make(chan permissionDecisionCall, 2)}
	chat.orch = session
	a.mirrorActive(chat)
	a.onClaudeFor(chat, claude.Message{
		Type: "permission_request", RequestID: 3, ToolName: "Bash",
		Input: json.RawMessage(`{"command":"npm test"}`), Prompt: "Claude wants to run npm test",
	})
	tt.Frame()
	if !tt.HasText("Claude 请求权限") || !tt.HasText("Bash") || !tt.HasText("npm test") ||
		!tt.HasText("允许一次") || !tt.HasText("拒绝") {
		t.Fatalf("card texts missing: %q", tt.Texts())
	}
	if err := tt.Click("permission allow"); err != nil {
		t.Fatal(err)
	}
	if call := waitPermissionDecision(t, session.decisions); call.requestID != 3 || !call.allow {
		t.Fatalf("allow click %+v", call)
	}
	tt.Frame()
	if _, ok := tt.Find("permission allow"); ok || !tt.HasText("已允许") {
		t.Fatalf("allowed card still offers buttons: %q", tt.Texts())
	}

	a.onClaudeFor(chat, claude.Message{Type: "permission_request", RequestID: 4, ToolName: "Read", Input: json.RawMessage(`{"file_path":"README.md"}`)})
	a.onClaudeFor(chat, claude.Message{Type: "permission_expired", RequestID: 4})
	tt.Frame()
	if !tt.HasText("已失效") {
		t.Fatalf("expired card did not settle: %q", tt.Texts())
	}
}

func TestPermissionDecisionsReachSessionAndRestoreOnFailure(t *testing.T) {
	a := New("")
	posted := make(chan func(), 2)
	a.post = func(fn func()) { posted <- fn }
	c := a.active()
	s := &permissionSession{decisions: make(chan permissionDecisionCall, 2)}
	c.orch, c.generation = s, 3
	a.onClaudeFor(c, claude.Message{Type: "permission_request", RequestID: 7, ToolName: "Bash", Input: json.RawMessage(`{"command":"make"}`)})
	a.decidePermission(c, c.items[0], true)
	call := waitPermissionDecision(t, s.decisions)
	if call.requestID != 7 || !call.allow || c.items[0].PermissionState != permissionAllowed {
		t.Fatalf("allow %+v state=%q", call, c.items[0].PermissionState)
	}
	// A settled card cannot be answered again.
	a.decidePermission(c, c.items[0], false)
	select {
	case extra := <-s.decisions:
		t.Fatalf("duplicate decision %+v", extra)
	case <-time.After(50 * time.Millisecond):
	}

	a.onClaudeFor(c, claude.Message{Type: "permission_request", RequestID: 8, ToolName: "Bash", Input: json.RawMessage(`{"command":"make test"}`)})
	failed := &permissionSession{decisions: make(chan permissionDecisionCall, 1), decideErr: errors.New("pipe closed")}
	c.orch = failed
	item := c.items[1]
	a.decidePermission(c, item, false)
	waitPermissionDecision(t, failed.decisions)
	waitCallback(t, posted)
	if c.items[1].PermissionState != permissionPending || c.items[1].PermissionError != "pipe closed" {
		t.Fatalf("failure state %+v", c.items[1])
	}
	if len(c.items) != 3 || c.items[2].Kind != ChatNotice || !c.items[2].IsErr {
		t.Fatalf("failure notice %+v", c.items)
	}
}

func TestPermissionCardsExpireOnRestartCloseAndFrame(t *testing.T) {
	a := New("")
	posted := make(chan func(), 2)
	a.post = func(fn func()) { posted <- fn }
	c := a.active()
	a.onClaudeFor(c, claude.Message{Type: "permission_request", RequestID: 9, ToolName: "Bash", Input: json.RawMessage(`{"command":"x"}`)})
	a.onClaudeFor(c, claude.Message{Type: "permission_expired", RequestID: 9})
	if c.items[0].PermissionState != permissionExpired {
		t.Fatal("expiry frame did not settle the card")
	}

	a.onClaudeFor(c, claude.Message{Type: "permission_request", RequestID: 10, ToolName: "Bash", Input: json.RawMessage(`{"command":"y"}`)})
	a.onChatOrchestratorClosed(c)
	if c.items[1].PermissionState != permissionExpired {
		t.Fatal("sidecar close left a pending card")
	}

	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	startSidecar = func(context.Context, claude.Options) (claudeSession, error) {
		return nil, errors.New("stub start")
	}
	a.runCtx = context.Background()
	a.onClaudeFor(c, claude.Message{Type: "permission_request", RequestID: 11, ToolName: "Bash", Input: json.RawMessage(`{"command":"z"}`)})
	a.startChatOrchestrator(c)
	if len(c.items) != 4 || c.items[3].PermissionState != permissionExpired {
		t.Fatalf("restart left a pending card: %+v", c.items)
	}
	waitCallback(t, posted)
}

func TestStaleGenerationPermissionRequestIsIgnored(t *testing.T) {
	a := New("")
	c := a.active()
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	s := &permissionSession{messages: make(chan claude.Message, 1)}
	c.generation = 3
	s.messages <- claude.Message{Type: "permission_request", RequestID: 12, ToolName: "Bash", Input: json.RawMessage(`{"command":"x"}`)}
	close(s.messages)
	go a.readChatOrchestrator(c, s, 2)
	waitCallback(t, posted) // the stale event callback
	waitCallback(t, posted) // the close callback of the old generation
	if len(c.items) != 0 {
		t.Fatalf("stale generation appended %+v", c.items)
	}
}
