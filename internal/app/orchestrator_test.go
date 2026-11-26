package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"jijm/internal/claude"
)

func waitOptions(t *testing.T, started <-chan claude.Options) claude.Options {
	t.Helper()
	select {
	case opts := <-started:
		return opts
	case <-time.After(2 * time.Second):
		t.Fatal("the sidecar was never started")
		return claude.Options{}
	}
}

func TestStartChatOrchestratorUsesALocalProjectCwd(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	a.cwd = "/local/work"
	a.hcPath = "/opt/hc/bin/hc"
	a.projects = []Project{{ID: "p1", Name: "app", Path: "/local/app"}}
	c := newChatState("chat 1", "p1")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.startChatOrchestrator(c)
	opts := waitOptions(t, started)

	if opts.Cwd != "/local/app" {
		t.Fatalf("local project cwd %q, want /local/app", opts.Cwd)
	}
	if !strings.Contains(opts.SystemPrompt, "Project cwd: /local/app") {
		t.Fatalf("prompt lost the local project path:\n%s", opts.SystemPrompt)
	}
	if opts.HCPath != "/opt/hc/bin/hc" {
		t.Fatalf("sidecar hc path %q, want the resolved executable", opts.HCPath)
	}
}

// A chat with no project still gets the supervisor contract, the shell cwd
// and the chat scope: nothing it needs lives only in the README.
// TestStartChatOrchestratorCarriesTheAutoTitleFlag checks the sidecar start
// options follow the chat's eligibility: a new chat may title itself, an old
// one must never trigger the title model call.
func TestStartChatOrchestratorCarriesTheAutoTitleFlag(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 2)
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	for _, tc := range []struct {
		name string
		auto bool
	}{
		{"eligible chat", true},
		{"legacy chat", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := New("")
			a.runCtx = context.Background()
			a.cwd = "/local/work"
			c := newChatState("chat 1", "")
			c.meta.AutoTitle = tc.auto
			a.chats = []*chatState{c}
			a.activeChatID = c.meta.ID
			a.loadActiveMirror(c)

			a.startChatOrchestrator(c)
			opts := waitOptions(t, started)
			if opts.AutoTitle != tc.auto {
				t.Fatalf("AutoTitle %v, want %v", opts.AutoTitle, tc.auto)
			}
		})
	}
}

func TestChatPromptCarriesRuntimeContextWithoutAProject(t *testing.T) {
	a := New("")
	a.cwd = "/local/work"
	c := newChatState("chat 1", "")

	prompt, cwd, project := a.chatPrompt(c)
	if cwd != "/local/work" || project != nil {
		t.Fatalf("cwd %q, project %+v", cwd, project)
	}
	for _, want := range []string{
		"Shell cwd: /local/work",
		"start workers with --cwd /local/work",
		"hc runs on the local machine",
		"hc exec openssl rand -hex 8",
		"jijm.run=",
		"jijm.kind=",
		"Active chat: chat 1",
		"jijm.chat=" + c.meta.ID,
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "Active project:") {
		t.Errorf("a chat without a project got the project contract:\n%s", prompt)
	}
}

func TestStartChatOrchestratorKeepsLocalCwdForARemoteProject(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	a.cwd = "/local/work"
	a.projects = []Project{{ID: "p1", Name: "app", Machine: "box", Path: "/srv/app"}}
	c := newChatState("chat 1", "p1")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.startChatOrchestrator(c)
	opts := waitOptions(t, started)

	// The sidecar is local; /srv/app exists only on box. Using it as the
	// Go process cwd would make the sidecar fail to start.
	if opts.Cwd != "/local/work" {
		t.Fatalf("remote project cwd %q, want the local /local/work", opts.Cwd)
	}
	if !strings.Contains(opts.SystemPrompt, "Project machine: box") ||
		!strings.Contains(opts.SystemPrompt, "Project cwd: /srv/app") {
		t.Fatalf("prompt lost the remote project contract:\n%s", opts.SystemPrompt)
	}
	// The sidecar's own cwd is local; the prompt must not let the agent
	// mistake the remote path for it.
	if !strings.Contains(opts.SystemPrompt, "Shell cwd: /local/work") {
		t.Fatalf("prompt lost the shell cwd:\n%s", opts.SystemPrompt)
	}
}

// A project bound to a paired jijm host is represented as Machine "" (or
// "local") plus the host id, and its Path lives on that host. That path must
// never become the local sidecar cwd either: exec would fail to chdir into
// a directory this machine does not have.
func TestStartChatOrchestratorKeepsLocalCwdForAPairedHostProject(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.localDocs = mustOpenLocalDocs(t, t.TempDir())
	a.runCtx = context.Background()
	a.cwd = "/local/work"
	a.projects = []Project{{ID: "p1", Name: "Work", HostID: remoteHostTestID, Path: "/home/user/Work"}}
	c := newChatState("chat 1", "p1")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.startChatOrchestrator(c)
	opts := waitOptions(t, started)

	if opts.Cwd != "/local/work" {
		t.Fatalf("paired host project cwd %q, want the local /local/work", opts.Cwd)
	}
	if !strings.Contains(opts.SystemPrompt, "Shell cwd: /local/work") {
		t.Fatalf("prompt lost the shell cwd:\n%s", opts.SystemPrompt)
	}
}

// The same gate at helper level: only a path that lives on this machine may
// be the sidecar cwd. A project whose HostID is this device is local, one
// bound to another paired host is not, and a legacy hc machine row is not.
func TestChatSidecarCwdOnlyUsesAPathOnThisDevice(t *testing.T) {
	const localID = "bbbbbbbbbbbbbbbb"
	for _, tc := range []struct {
		name    string
		project *Project
		want    string
	}{
		{"no project", nil, "/local/work"},
		{"local project", &Project{Path: "/local/app"}, "/local/app"},
		{"local machine name", &Project{Machine: "local", Path: "/local/app"}, "/local/app"},
		{"this device host id", &Project{HostID: localID, Path: "/local/app"}, "/local/app"},
		{"paired host", &Project{HostID: remoteHostTestID, Path: "/home/user/Work"}, "/local/work"},
		{"legacy hc machine", &Project{Machine: "box", Path: "/srv/app"}, "/local/work"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := chatSidecarCwd("/local/work", tc.project, localID); got != tc.want {
				t.Fatalf("cwd %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSDKMapsAssistantToolAndNotice(t *testing.T) {
	a := New("")
	a.applySDK(json.RawMessage(`{
		"type":"assistant","uuid":"u1",
		"message":{"role":"assistant","content":[
			{"type":"text","text":"Starting a worker."},
			{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"hc run --bg jijm-claude 'fix it'"}}
		]}
	}`))

	if len(a.chat) != 2 {
		t.Fatalf("chat %+v", a.chat)
	}
	if a.chat[0].Kind != ChatAssistant || a.chat[0].Text != "Starting a worker." {
		t.Fatalf("assistant %+v", a.chat[0])
	}
	tool := a.chat[1]
	if tool.Kind != ChatTool || tool.ToolName != "Bash" ||
		tool.ToolDetail != "hc run --bg jijm-claude 'fix it'" || tool.ToolDone {
		t.Fatalf("tool %+v", tool)
	}
	if !a.orchWorking {
		t.Fatal("an assistant event means the turn is working")
	}

	a.applySDK(json.RawMessage(`{
		"type":"user","message":{"role":"user","content":[
			{"type":"tool_result","tool_use_id":"tu1","content":[{"type":"text","text":"t7"}]}
		]}
	}`))
	if !a.chat[1].ToolDone || !a.chat[1].ToolOK || a.chat[1].ToolSummary != "t7" {
		t.Fatalf("finished tool %+v", a.chat[1])
	}

	a.applySDK(json.RawMessage(`{"type":"result","subtype":"success","is_error":false}`))
	if a.orchWorking {
		t.Fatal("a result ends the working state")
	}

	a.applySDK(json.RawMessage(`{"type":"result","subtype":"error_during_execution","is_error":true,"result":"boom"}`))
	last := a.chat[len(a.chat)-1]
	if last.Kind != ChatNotice || !last.IsErr ||
		!strings.Contains(last.Text, "error_during_execution") ||
		!strings.Contains(last.Text, "boom") {
		t.Fatalf("notice %+v", last)
	}
}

func TestSDKRepeatedAssistantMessageUpdatesInPlace(t *testing.T) {
	a := New("")
	msg := json.RawMessage(`{
		"type":"assistant","uuid":"same",
		"message":{"role":"assistant","content":[{"type":"text","text":"one"}]}
	}`)
	a.applySDK(msg)
	a.applySDK(json.RawMessage(`{
		"type":"assistant","uuid":"same",
		"message":{"role":"assistant","content":[{"type":"text","text":"one"}]}
	}`))
	if len(a.chat) != 1 {
		t.Fatalf("chat %+v", a.chat)
	}
}

func TestSessionIDIsSavedForResume(t *testing.T) {
	// An earlier queued patch can create the file before the session patch
	// reaches disk. Drain both boundaries instead of treating existence as ack.
	waitSettings()
	settingsFile(t)

	a := New("")
	a.applySDK(json.RawMessage(`{"type":"system","subtype":"init","session_id":"sess-1"}`))
	waitSettings()
	if got := loadSettings().SessionID; got != "sess-1" {
		t.Fatalf("saved session id %q", got)
	}
}

func TestOrchestratorExitAddsNotice(t *testing.T) {
	a := New("")
	a.orch = &fakeOrch{}
	a.onOrchestratorClosed()
	if a.orch != nil {
		t.Fatal("a closed sidecar must disable the composer")
	}
	if len(a.chat) != 1 || a.chat[0].Kind != ChatNotice || !a.chat[0].IsErr {
		t.Fatalf("chat %+v", a.chat)
	}
}

func TestTurnEndStopsTheSpinner(t *testing.T) {
	a := New("")
	a.orchWorking = true
	a.onClaude(claude.Message{Type: "turn_end", Subtype: "success"})
	if a.orchWorking {
		t.Fatal("turn_end must stop the spinner")
	}
}

// gatedOrch reports every Interrupt and blocks one until release.
type gatedOrch struct {
	started chan struct{}
	release chan struct{}
}

func (g *gatedOrch) Turn(context.Context, string, ...claude.Image) error { return nil }
func (g *gatedOrch) Interrupt(ctx context.Context) error {
	g.started <- struct{}{}
	select {
	case <-g.release:
	case <-ctx.Done():
	}
	return nil
}
func (g *gatedOrch) Close() error                  { return nil }
func (g *gatedOrch) Events() <-chan claude.Message { return nil }

// countingOrch reports interrupts and turns without blocking.
type countingOrch struct {
	interrupts chan struct{}
	turns      chan string
}

func (c *countingOrch) Turn(_ context.Context, text string, _ ...claude.Image) error {
	c.turns <- text
	return nil
}
func (c *countingOrch) Interrupt(context.Context) error {
	c.interrupts <- struct{}{}
	return nil
}
func (c *countingOrch) Close() error                  { return nil }
func (c *countingOrch) Events() <-chan claude.Message { return nil }

func waitTurn(t *testing.T, turns <-chan string, want string) {
	t.Helper()
	select {
	case got := <-turns:
		if got != want {
			t.Fatalf("turn %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("turn %q was never sent", want)
	}
}

func TestRestartDuringInterruptClearsActing(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	restarted := make(chan claude.Options, 2)
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		restarted <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	c := newChatState("chat 1", "")
	first := &gatedOrch{started: make(chan struct{}, 1), release: make(chan struct{})}
	c.orch = first
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	a.stopOrchestrator()
	select {
	case <-first.started:
	case <-time.After(2 * time.Second):
		t.Fatal("Interrupt was never called")
	}
	if !c.orchActing {
		t.Fatal("acting must be set while the interrupt is in flight")
	}
	gen := c.generation

	// A project/document sync restarts the idle sidecar while the interrupt
	// is still flying. The old callback will be dropped by the generation
	// bump, so the restart itself must clear acting.
	a.restartChatOrchestrator(c)
	if c.orchActing {
		t.Fatal("the restart left a stale acting flag")
	}
	select {
	case <-restarted:
	case <-time.After(2 * time.Second):
		t.Fatal("the restart did not start a new sidecar")
	}

	close(first.release)

	// The chat is usable again: it can send and stop on the new sidecar.
	second := &countingOrch{interrupts: make(chan struct{}, 2), turns: make(chan string, 2)}
	c.orch = second
	c.orchStarting = false
	a.mirrorActive(c)

	a.send("hello")
	waitTurn(t, second.turns, "hello")

	a.stopOrchestrator()
	select {
	case <-second.interrupts:
	case <-time.After(2 * time.Second):
		t.Fatal("the restarted chat refused to stop")
	}
	if !c.orchActing {
		t.Fatal("a new stop must set acting")
	}

	// The old interrupt returns after the restart. Its callback carries the
	// old generation, so it must not clear the new stop's acting flag.
	a.finishInterrupt(c, gen, nil)
	if !c.orchActing {
		t.Fatal("a dropped interrupt cleared the current acting flag")
	}
	a.stopOrchestrator() // acting is still true: no second interrupt
	select {
	case <-second.interrupts:
		t.Fatal("stop was sent twice while the first one acted")
	case <-time.After(100 * time.Millisecond):
	}

	// The current interrupt completes and clears its own flag.
	a.finishInterrupt(c, c.generation, nil)
	if c.orchActing {
		t.Fatal("the current interrupt did not clear acting")
	}
}

// queuedFrame is one input-queue depth report from the sidecar.
func queuedFrame(n int) claude.Message {
	depth := n
	return claude.Message{Type: "queued", Queued: &depth}
}

func TestTurnEndDefersAlignmentWhileATurnIsQueued(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	restarted := make(chan claude.Options, 2)
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		restarted <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	a.projects = []Project{{ID: "p2", Name: "docs", Path: "/tmp/docs"}}
	a.projectsLoaded = true
	c := newChatState("chat 1", "p2")
	orch := &fakeOrch{turns: make(chan string, 4)}
	c.orch = orch
	c.orchProjectID = "p1"
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	// The second message is written to the sidecar's queue during the first
	// turn. Turn's UI callback does not run in this test, so clear sending
	// the way that callback does.
	a.send("one")
	waitTurn(t, orch.turns, "one")
	c.sending = false
	a.send("two")
	waitTurn(t, orch.turns, "two")
	c.sending = false

	// The first turn ends while the sidecar reports "two" in its queue.
	// Restarting for the project mismatch would silently drop it.
	a.onClaudeFor(c, queuedFrame(1))
	a.onClaudeFor(c, claude.Message{Type: "turn_end"})
	select {
	case <-restarted:
		t.Fatal("the sidecar restarted with a turn still queued")
	case <-time.After(150 * time.Millisecond):
	}

	// The queue drains before the queued turn's own end, which aligns.
	a.onClaudeFor(c, queuedFrame(0))
	a.onClaudeFor(c, claude.Message{Type: "turn_end"})
	select {
	case <-restarted:
	case <-time.After(2 * time.Second):
		t.Fatal("alignment never ran after the queue drained")
	}
}

func TestMergedQueuedMessagesDoNotBlockAlignment(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	restarted := make(chan claude.Options, 2)
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		restarted <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	a.projects = []Project{{ID: "p2", Name: "docs", Path: "/tmp/docs"}}
	a.projectsLoaded = true
	c := newChatState("chat 1", "p2")
	orch := &fakeOrch{turns: make(chan string, 4)}
	c.orch = orch
	c.orchProjectID = "p1"
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	for _, text := range []string{"one", "two", "three"} {
		a.send(text)
		waitTurn(t, orch.turns, text)
		c.sending = false
	}

	// The SDK merges all three queued messages into one turn: the depth
	// rises and drains, but exactly one turn_end arrives.
	for _, n := range []int{1, 2, 3, 2, 1, 0} {
		a.onClaudeFor(c, queuedFrame(n))
	}
	a.onClaudeFor(c, claude.Message{Type: "turn_end"})

	select {
	case <-restarted:
	case <-time.After(2 * time.Second):
		t.Fatal("a merged turn kept alignment blocked forever")
	}
}
