package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
)

// TestSDKResultErrorKeepsSubtypeAndErrors covers the first failure mode:
// the result frame is the only place the SDK reports some errors, and it
// carries them in errors, not result.
func TestSDKResultErrorKeepsSubtypeAndErrors(t *testing.T) {
	a := New("")
	a.applySDK(json.RawMessage(`{
		"type":"result","subtype":"error_during_execution","is_error":true,
		"errors":["permission denied","retry with a smaller context"]
	}`))
	last := a.chat[len(a.chat)-1]
	if last.Kind != ChatNotice || !last.IsErr ||
		!strings.Contains(last.Text, "error_during_execution") ||
		!strings.Contains(last.Text, "permission denied") ||
		!strings.Contains(last.Text, "retry with a smaller context") {
		t.Fatalf("result error row %+v", last)
	}

	// No result and no errors still leaves the subtype on screen instead of
	// silently dropping the error.
	a.applySDK(json.RawMessage(`{"type":"result","subtype":"error_max_turns","is_error":true}`))
	last = a.chat[len(a.chat)-1]
	if last.Kind != ChatNotice || !last.IsErr || !strings.Contains(last.Text, "error_max_turns") {
		t.Fatalf("empty result error row %+v", last)
	}
}

// TestTurnEndErrorFrameShowsSubtypeAndErrors feeds the sidecar's turn_end
// frame on its own, the fallback path when no result event explains it.
func TestTurnEndErrorFrameShowsSubtypeAndErrors(t *testing.T) {
	a := New("")
	c := a.active()
	a.onClaudeFor(c, claude.Message{
		Type:    "turn_end",
		Subtype: "error_during_execution",
		IsError: true,
		Errors:  []string{"sidecar exploded"},
	})
	last := c.items[len(c.items)-1]
	if last.Kind != ChatNotice || !last.IsErr ||
		!strings.Contains(last.Text, "error_during_execution") ||
		!strings.Contains(last.Text, "sidecar exploded") {
		t.Fatalf("turn_end error row %+v", last)
	}
}

// TestTurnEndDoesNotRepeatTheResultError keeps a real stream from showing
// the same failure twice: the result event precedes turn_end.
func TestTurnEndDoesNotRepeatTheResultError(t *testing.T) {
	a := New("")
	c := a.active()
	a.applySDKFor(c, json.RawMessage(`{
		"type":"result","subtype":"error_during_execution","is_error":true,
		"errors":["boom"]
	}`))
	n := len(c.items)
	a.onClaudeFor(c, claude.Message{
		Type:    "turn_end",
		Subtype: "error_during_execution",
		IsError: true,
		Errors:  []string{"boom"},
	})
	if len(c.items) != n {
		t.Fatalf("turn_end repeated the result error: %+v", c.items)
	}
}

// TestChatTabMarksALostSidecar draws the error on the tab itself, so a
// background chat whose sidecar died is visible before it is selected.
func TestChatTabMarksALostSidecar(t *testing.T) {
	render := func(second *chatState) *ui.Tester {
		a := New("")
		first := newChatState("chat 1", "")
		a.chats = []*chatState{first, second}
		a.activeChatID = first.meta.ID
		a.loadActiveMirror(first)
		return ui.NewTester(a.View, 1100, 720)
	}

	failed := newChatState("chat 2", "")
	failed.orchErr = "Claude 编排器已退出"
	if tt := render(failed); !tt.HasText("chat error chat 2") {
		t.Fatalf("the failed tab has no marker: %q", tt.Texts())
	}

	// A chat with messages but no sidecar and no recorded error is lost
	// just the same.
	unstarted := newChatState("chat 2", "")
	unstarted.items = []ChatItem{{ID: "msg:1", Kind: ChatUser, Text: "hello"}}
	if tt := render(unstarted); !tt.HasText("chat error chat 2") {
		t.Fatalf("a nil sidecar left no marker: %q", tt.Texts())
	}
}

// TestBackgroundChatExitToasts checks that a sidecar death in a chat that
// is not on screen still reaches the person.
func TestBackgroundChatExitToasts(t *testing.T) {
	a := New("")
	first := newChatState("chat 1", "")
	second := newChatState("chat 2", "")
	second.orch = &fakeOrch{}
	a.chats = []*chatState{first, second}
	a.activeChatID = first.meta.ID
	a.loadActiveMirror(first)

	a.onChatOrchestratorClosed(second)

	if len(a.notices) != 1 || !a.notices[0].isErr ||
		!strings.Contains(a.notices[0].text, "chat 2") {
		t.Fatalf("no toast for the background chat: %+v", a.notices)
	}
	if second.orchErr == "" {
		t.Fatal("the closed sidecar left no error state")
	}
	last := second.items[len(second.items)-1]
	if last.Kind != ChatNotice || !last.IsErr {
		t.Fatalf("no error row in the background chat: %+v", last)
	}
}

func TestNotifyKeyIncludesLostAndRemovedState(t *testing.T) {
	for _, status := range []string{"lost", "removed"} {
		key := notifyKey(Run{Terminal: "t1", Turn: 3, Status: status})
		if want := "t1|3|" + status; key != want {
			t.Fatalf("%s key %q, want %q", status, key, want)
		}
	}
	if notifyKey(Run{Terminal: "t1", Turn: 3, Status: "done"}) ==
		notifyKey(Run{Terminal: "t1", Turn: 3, Status: "lost"}) {
		t.Fatal("a done run and a lost run at the same turn share a key")
	}
}

func TestSidecarStderrIsWrittenToTheLogFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_LOG_DIR", dir)

	log := &sidecarLog{}
	if _, err := log.Write([]byte("node: cannot find module\n")); err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	want := filepath.Join(dir, "sidecar.log")
	if got := log.Ensure(); got != want {
		t.Fatalf("log path %q, want %q", got, want)
	}
	raw, err := os.ReadFile(want)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "cannot find module") {
		t.Fatalf("stderr not on disk: %q", raw)
	}
}

func TestStartChatOrchestratorSendsStderrToTheLog(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.startChatOrchestrator(c)
	opts := waitOptions(t, started)
	if opts.Stderr != a.orchLog {
		t.Fatalf("sidecar stderr %T, want the app log", opts.Stderr)
	}
}

// closeRecorderSidecar reports Close so a force restart can be observed.
type closeRecorderSidecar struct {
	closed chan struct{}
	once   sync.Once
}

func (o *closeRecorderSidecar) Turn(context.Context, string, ...claude.Image) error { return nil }
func (o *closeRecorderSidecar) Interrupt(context.Context) error                     { return nil }
func (o *closeRecorderSidecar) Events() <-chan claude.Message                       { return nil }
func (o *closeRecorderSidecar) Close() error {
	o.once.Do(func() { close(o.closed) })
	return nil
}

func TestForceRestartReplacesALiveSidecar(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	restarted := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		restarted <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	c := newChatState("chat 1", "")
	oldSidecar := &closeRecorderSidecar{closed: make(chan struct{})}
	c.orch = oldSidecar
	c.orchWorking = true // a wedged turn must not veto a person's restart
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.forceRestartOrchestrator()

	waitOptions(t, restarted)
	select {
	case <-oldSidecar.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("the forced restart did not close the old sidecar")
	}
	if c.orchWorking || c.orchQueued != 0 {
		t.Fatalf("forced restart kept stale state: %+v", c)
	}
}

func TestResumeFailureOffersANewSessionWithoutTheOldID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	t.Setenv("JIJM_SETTINGS", path)
	if err := saveSettings(settingsState{SessionID: "sess-old"}); err != nil {
		t.Fatal(err)
	}

	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	starts := make(chan claude.Options, 2)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		starts <- opts
		if opts.Resume != "" {
			return nil, errors.New("No conversation found with session ID: " + opts.Resume)
		}
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "")
	c.meta.SessionID = "sess-old"
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.startChatOrchestrator(c)
	first := waitOptions(t, starts)
	if first.Resume != "sess-old" {
		t.Fatalf("first start resumed %q", first.Resume)
	}
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the failed start was never reported")
	}
	if !strings.Contains(c.orchErr, "会话不存在") && !strings.Contains(c.orchErr, "无法恢复") {
		t.Fatalf("resume failure text %q", c.orchErr)
	}
	last := c.items[len(c.items)-1]
	if last.Kind != ChatNotice || last.Action != chatActionNewSession {
		t.Fatalf("the error row has no new-session action: %+v", last)
	}

	// The offer clears both copies of the old id and starts without it.
	a.startNewSessionFor(c)
	second := waitOptions(t, starts)
	if second.Resume != "" {
		t.Fatalf("new session still resumed %q", second.Resume)
	}
	if c.meta.SessionID != "" {
		t.Fatalf("chat kept session id %q", c.meta.SessionID)
	}
	waitSettings()
	if got := loadSettings().SessionID; got != "" {
		t.Fatalf("legacy settings kept session id %q", got)
	}
}

func TestUnavailableSidecarTextDiffersFromAResumeFailure(t *testing.T) {
	a := New("")
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.failChatStart(c, c.generation, "",
		errors.Join(claude.ErrUnavailable, errors.New("node not found in PATH")))

	if !strings.Contains(c.orchErr, "Node/sidecar 不可用") {
		t.Fatalf("unavailable text %q", c.orchErr)
	}
	if strings.Contains(c.orchErr, "会话不存在") {
		t.Fatalf("an unavailable sidecar was reported as a missing session: %q", c.orchErr)
	}
}

// TestDeletedProjectRefreshesEveryChatSidecar covers a background chat
// still bound to a deleted project: switching back must not keep its old
// working directory.
func TestDeletedProjectRefreshesEveryChatSidecar(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	restarted := make(chan claude.Options, 2)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		restarted <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	a.cwd = "/local/work"
	a.projects = []Project{{ID: "p2", Name: "docs", Path: "/projects/p2"}}
	a.projectsLoaded = true

	first := newChatState("chat 1", "p2")
	first.orch = &fakeOrch{}
	first.orchProjectID = "p2"
	background := newChatState("chat 2", "p1")
	background.orch = &fakeOrch{}
	background.orchProjectID = "p1"
	a.chats = []*chatState{first, background}
	a.activeChatID = first.meta.ID
	a.loadActiveMirror(first)

	a.syncOrchestratorProject()

	if background.meta.ProjectID != "" {
		t.Fatalf("deleted project kept on the background chat: %q", background.meta.ProjectID)
	}
	opts := waitOptions(t, restarted)
	if opts.Cwd != "/local/work" {
		t.Fatalf("background sidecar cwd %q, want the local fallback", opts.Cwd)
	}
	if strings.Contains(opts.SystemPrompt, "/projects/p1") {
		t.Fatalf("the background sidecar kept the deleted project prompt:\n%s", opts.SystemPrompt)
	}
}

// TestSelectChatRefreshesAStaleSidecar covers a background chat whose idle
// sidecar was started before its project was known.
func TestSelectChatRefreshesAStaleSidecar(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	restarted := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		restarted <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	a.cwd = "/local/work"
	a.projects = []Project{{ID: "p2", Name: "docs", Path: "/projects/p2"}}
	a.projectsLoaded = true

	first := newChatState("chat 1", "")
	background := newChatState("chat 2", "p2")
	background.orch = &fakeOrch{}
	background.orchProjectID = "" // started before the project was known
	a.chats = []*chatState{first, background}
	a.activeChatID = first.meta.ID
	a.loadActiveMirror(first)

	a.selectChat(background.meta.ID)

	opts := waitOptions(t, restarted)
	if opts.Cwd != "/projects/p2" {
		t.Fatalf("switched-to sidecar cwd %q, want the project path", opts.Cwd)
	}
}

func TestQueueDepthIsVisibleNextToTheOrchestratorIcon(t *testing.T) {
	a := New("")
	a.onClaudeFor(a.active(), queuedFrame(2))

	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("+2") {
		t.Fatalf("queue depth is invisible: %q", tt.Texts())
	}

	// The count is what still waits in the sidecar queue: when the SDK
	// picks a turn up the frame reports the smaller depth.
	b := New("")
	b.onClaudeFor(b.active(), queuedFrame(2))
	b.onClaudeFor(b.active(), queuedFrame(0))
	tt = ui.NewTester(b.View, 1100, 720)
	if tt.HasText("+2") || tt.HasText("+0") {
		t.Fatalf("a consumed turn still shows as queued: %q", tt.Texts())
	}
}

// failingTurnSidecar fails every Turn, like a closed stdin pipe.
type failingTurnSidecar struct {
	err error
}

func (f *failingTurnSidecar) Turn(context.Context, string, ...claude.Image) error { return f.err }
func (f *failingTurnSidecar) Interrupt(context.Context) error                     { return nil }
func (f *failingTurnSidecar) Close() error                                        { return nil }
func (f *failingTurnSidecar) Events() <-chan claude.Message                       { return nil }

func TestTurnWriteFailureKeepsTheMessageForAResend(t *testing.T) {
	a := New("")
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	c.orch = &failingTurnSidecar{err: errors.New("broken pipe")}
	a.mirrorActive(c)

	a.send("hello")
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the failed write was never reported")
	}

	if len(c.pending) != 1 || c.pending[0].text != "hello" {
		t.Fatalf("the failed turn was dropped: %v", c.pending)
	}
	var row *ChatItem
	for i := range c.items {
		if c.items[i].Kind == ChatUser {
			row = &c.items[i]
		}
	}
	if row == nil || !row.Undelivered {
		t.Fatalf("the user row is not marked undelivered: %+v", c.items)
	}
	last := c.items[len(c.items)-1]
	if last.Kind != ChatNotice || !last.IsErr ||
		!strings.Contains(last.Text, "未送达") {
		t.Fatalf("no delivery error row: %+v", last)
	}

	// The kept turn goes out on the next sidecar.
	orch := &fakeOrch{turns: make(chan string, 1)}
	a.flushChatPending(c, orch, c.generation)
	waitTurn(t, orch.turns, "hello")
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the resend never reported success")
	}
	if len(c.pending) != 0 {
		t.Fatalf("pending after a successful resend: %v", c.pending)
	}
	for _, item := range c.items {
		if item.Kind == ChatUser && item.Undelivered {
			t.Fatalf("the resent row is still marked undelivered: %+v", item)
		}
	}
}

// gatedTurnSidecar holds Turn until the test releases it, so a restart
// can hit while the turn is still in flight.
type gatedTurnSidecar struct {
	entered chan struct{}
	release chan struct{}
	err     error
}

func (g *gatedTurnSidecar) Turn(context.Context, string, ...claude.Image) error {
	g.entered <- struct{}{}
	<-g.release
	return g.err
}

func (g *gatedTurnSidecar) Interrupt(context.Context) error { return nil }
func (g *gatedTurnSidecar) Close() error                    { return nil }
func (g *gatedTurnSidecar) Events() <-chan claude.Message   { return nil }

// undeliveredRow finds the user row a pending turn came from.
func undeliveredRow(c *chatState, id string) *ChatItem {
	for i := range c.items {
		if c.items[i].ID == id && c.items[i].Kind == ChatUser {
			return &c.items[i]
		}
	}
	return nil
}

// TestRestartDuringAFlushKeepsThePendingTurns covers a flush that is in
// flight when the sidecar is replaced: the turns already removed from
// pending must come back, stay visibly undelivered and remain resendable.
func TestRestartDuringAFlushKeepsThePendingTurns(t *testing.T) {
	a := New("")
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	first := a.appendUserFor(c, "one", nil)
	second := a.appendUserFor(c, "two", nil)
	session := &gatedTurnSidecar{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
		err:     errors.New("broken pipe"),
	}
	gen := c.generation
	c.pending = []pendingTurn{{text: "one", id: first}, {text: "two", id: second}}
	c.sending = true
	c.sendingGen = gen
	a.mirrorActive(c)

	a.flushChatPending(c, session, gen)
	<-session.entered

	// A forced restart replaces the sidecar while the flush is blocked.
	c.generation++
	close(session.release)
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the interrupted flush was never reported")
	}

	if c.sending {
		t.Fatal("the interrupted flush left sending stuck")
	}
	if len(c.pending) != 2 || c.pending[0].text != "one" || c.pending[1].text != "two" {
		t.Fatalf("the interrupted turns were not restored: %+v", c.pending)
	}
	for _, id := range []string{first, second} {
		if row := undeliveredRow(c, id); row == nil || !row.Undelivered {
			t.Fatalf("row %s is not marked undelivered: %+v", id, c.items)
		}
	}

	// The next sidecar delivers them, and the marks clear.
	orch := &fakeOrch{turns: make(chan string, 2)}
	a.flushChatPending(c, orch, c.generation)
	waitTurn(t, orch.turns, "one")
	waitTurn(t, orch.turns, "two")
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the resend never reported success")
	}
	if len(c.pending) != 0 {
		t.Fatalf("pending after the resend: %+v", c.pending)
	}
	for _, id := range []string{first, second} {
		if row := undeliveredRow(c, id); row == nil || row.Undelivered {
			t.Fatalf("row %s is still marked undelivered: %+v", id, c.items)
		}
	}
}

// TestForceRestartDuringASendKeepsTheMessage covers a direct send that is
// in flight when the person forces a restart: sending is released and the
// message goes back to pending for the new sidecar instead of vanishing.
func TestForceRestartDuringASendKeepsTheMessage(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	startSidecar = func(context.Context, claude.Options) (claudeSession, error) {
		return nil, errors.New("stub start")
	}

	a := New("")
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	a.runCtx = context.Background()
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	session := &gatedTurnSidecar{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
		err:     errors.New("broken pipe"),
	}
	c.orch = session
	a.mirrorActive(c)

	a.send("hello")
	<-session.entered

	a.forceRestartOrchestrator()
	if c.sending {
		t.Fatal("the forced restart left sending stuck")
	}
	close(session.release)

	// The stale callback and the failed stub start both report through
	// the UI thread; wait for the turn to come back.
	deadline := time.After(2 * time.Second)
	for len(c.pending) == 0 {
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatal("the in-flight message was dropped by the restart")
		}
	}
	if len(c.pending) != 1 || c.pending[0].text != "hello" {
		t.Fatalf("pending after the restart: %+v", c.pending)
	}
	id := c.pending[0].id
	if row := undeliveredRow(c, id); row == nil || !row.Undelivered {
		t.Fatalf("the returned message is not marked undelivered: %+v", c.items)
	}

	// It can be sent again on a fresh sidecar.
	orch := &fakeOrch{turns: make(chan string, 1)}
	a.flushChatPending(c, orch, c.generation)
	waitTurn(t, orch.turns, "hello")
	drainPosts(t, posted)
	if len(c.pending) != 0 {
		t.Fatalf("pending after the resend: %+v", c.pending)
	}
	if row := undeliveredRow(c, id); row == nil || row.Undelivered {
		t.Fatalf("the resent row is still marked undelivered: %+v", c.items)
	}
}

// gatedRecordingSidecar records each turn and blocks the first one until
// the test releases it, so a send or a restart can hit a flush in flight.
// failAt fails the turns after that many successes.
type gatedRecordingSidecar struct {
	mu      sync.Mutex
	turns   []string
	failAt  int
	entered chan struct{}
	release chan struct{}
}

func (g *gatedRecordingSidecar) Turn(_ context.Context, text string, _ ...claude.Image) error {
	g.mu.Lock()
	g.turns = append(g.turns, text)
	n := len(g.turns)
	g.mu.Unlock()
	if n == 1 {
		select {
		case g.entered <- struct{}{}:
		default:
		}
		<-g.release
	}
	if g.failAt > 0 && n > g.failAt {
		return errors.New("boom")
	}
	return nil
}

func (g *gatedRecordingSidecar) Interrupt(context.Context) error { return nil }
func (g *gatedRecordingSidecar) Close() error                    { return nil }
func (g *gatedRecordingSidecar) Events() <-chan claude.Message   { return nil }

func (g *gatedRecordingSidecar) sent() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.turns...)
}

// TestSendDuringAFlushCannotOvertakeThePendingTurns covers the flush
// claiming sending: a direct send while queued turns are going out is
// refused instead of jumping in front of them.
func TestSendDuringAFlushCannotOvertakeThePendingTurns(t *testing.T) {
	a := New("")
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	c.items = []ChatItem{{ID: "u1", Kind: ChatUser, Text: "one", Undelivered: true}}
	c.pending = []pendingTurn{{text: "one", id: "u1"}}
	session := &gatedRecordingSidecar{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}

	a.flushChatPending(c, session, c.generation)
	select {
	case <-session.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the flush never started")
	}
	if !c.sending || !a.sending {
		t.Fatalf("the flush did not claim sending: chat=%+v app=%v", c, a.sending)
	}

	// Enter still reaches send, but the flush owns the turn, so the late
	// message cannot slip in before the queued ones.
	a.send("late")
	if len(c.pending) != 0 {
		t.Fatalf("a send slipped into pending during the flush: %+v", c.pending)
	}
	for _, item := range c.items {
		if item.Kind == ChatUser && item.Text == "late" {
			t.Fatalf("the overtaking turn was added: %+v", c.items)
		}
	}

	close(session.release)
	drainPosts(t, posted)
	if got := session.sent(); len(got) != 1 || got[0] != "one" {
		t.Fatalf("sent %v, want [one]", got)
	}
	if c.sending || c.sendingGen != 0 {
		t.Fatalf("the flush left sending held: %+v", c)
	}
	if row := undeliveredRow(c, "u1"); row == nil || row.Undelivered {
		t.Fatalf("the delivered row is still marked: %+v", c.items)
	}
}

// TestAcceptedSendAfterRestartIsNotResent covers a write that succeeded
// but whose generation changed before the callback: the turn must not go
// back to pending (that would send it twice), and the row gets a note.
func TestAcceptedSendAfterRestartIsNotResent(t *testing.T) {
	a := New("")
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	session := &gatedRecordingSidecar{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	c.orch = session
	a.mirrorActive(c)

	a.send("hello")
	select {
	case <-session.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the turn never reached the sidecar")
	}

	// The sidecar is replaced while the accepted turn is in flight.
	c.generation++
	close(session.release)
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the accepted turn never reported")
	}

	if len(c.pending) != 0 {
		t.Fatalf("an accepted turn was restored and will be sent twice: %+v", c.pending)
	}
	if got := session.sent(); len(got) != 1 || got[0] != "hello" {
		t.Fatalf("sent %v, want exactly [hello]", got)
	}
	var row, note bool
	for _, item := range c.items {
		if item.Kind == ChatUser && item.Text == "hello" {
			row = true
		}
		if item.Kind == ChatNotice && item.IsErr && strings.Contains(item.Text, "会话已被重启") {
			note = true
		}
	}
	if !row || !note {
		t.Fatalf("row=%v note=%v items=%+v", row, note, c.items)
	}
	if c.sending {
		t.Fatal("the stale callback left sending held")
	}
}

// TestRestartDuringAFlushKeepsDeliveredRowsDelivered covers a successful
// flush whose generation changed: the turns it already took are delivered,
// even though the callback no longer owns the chat.
func TestRestartDuringAFlushKeepsDeliveredRowsDelivered(t *testing.T) {
	a := New("")
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	c.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "one", Undelivered: true},
		{ID: "u2", Kind: ChatUser, Text: "two", Undelivered: true},
	}
	c.pending = []pendingTurn{{text: "one", id: "u1"}, {text: "two", id: "u2"}}
	session := &gatedRecordingSidecar{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}

	a.flushChatPending(c, session, c.generation)
	select {
	case <-session.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the flush never started")
	}
	c.generation++
	close(session.release)
	drainPosts(t, posted)

	if len(c.pending) != 0 {
		t.Fatalf("a delivered turn went back to pending: %+v", c.pending)
	}
	for _, id := range []string{"u1", "u2"} {
		if row := undeliveredRow(c, id); row == nil || row.Undelivered {
			t.Fatalf("delivered row %s is still marked: %+v", id, c.items)
		}
	}
	if c.sending {
		t.Fatal("the stale flush left sending held")
	}
}

// TestFailedFlushAfterRestartKeepsDeliveredRowsDelivered covers the failure
// branch: the turn before the failure was delivered and must lose its mark,
// while the failed turn and the ones behind it stay undelivered.
func TestFailedFlushAfterRestartKeepsDeliveredRowsDelivered(t *testing.T) {
	a := New("")
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	c.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "one", Undelivered: true},
		{ID: "u2", Kind: ChatUser, Text: "two", Undelivered: true},
	}
	c.pending = []pendingTurn{{text: "one", id: "u1"}, {text: "two", id: "u2"}}
	session := &gatedRecordingSidecar{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
		failAt:  1, // "one" succeeds, "two" fails
	}

	a.flushChatPending(c, session, c.generation)
	select {
	case <-session.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the flush never started")
	}
	c.generation++
	close(session.release)
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the interrupted flush was never reported")
	}

	if len(c.pending) != 1 || c.pending[0].text != "two" {
		t.Fatalf("pending %+v, want [two]", c.pending)
	}
	if row := undeliveredRow(c, "u1"); row == nil || row.Undelivered {
		t.Fatalf("the delivered row is still marked: %+v", c.items)
	}
	if row := undeliveredRow(c, "u2"); row == nil || !row.Undelivered {
		t.Fatalf("the failed row is not marked: %+v", c.items)
	}
	if c.sending {
		t.Fatal("the interrupted flush left sending held")
	}
}
