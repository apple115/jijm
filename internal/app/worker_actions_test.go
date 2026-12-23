package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
	"jijm/internal/remote"
)

// fakeWorkerAPI records the run-card controls' hc calls. It is safe for
// the goroutines the controls start.
type fakeWorkerAPI struct {
	mu sync.Mutex

	sendTexts  []string
	sendForces []bool
	sendErr    error
	// sendStarted is signalled once when Send is entered; sendBlock, when
	// non-nil, holds Send until the test closes it.
	sendStarted chan struct{}
	sendBlock   chan struct{}

	keysCalls []string
	keysErr   error

	interrupts      int
	interruptResult hc.InterruptResult
	interruptErr    error

	kills     int
	killState string
	killErr   error
	killed    []string

	rms     int
	rmErr   error
	removed []string

	lists    int
	listErr  error
	seq      uint64
	terminal []hc.Terminal
	// listStarted is signalled once when List is entered; listBlock, when
	// non-nil, holds List until the test closes it.
	listStarted chan struct{}
	listBlock   chan struct{}
}

func (f *fakeWorkerAPI) Send(_ context.Context, _ string, text string, force bool) (hc.SendResult, error) {
	f.mu.Lock()
	f.sendTexts = append(f.sendTexts, text)
	f.sendForces = append(f.sendForces, force)
	err := f.sendErr
	started, block := f.sendStarted, f.sendBlock
	f.sendStarted = nil
	f.mu.Unlock()
	if started != nil {
		started <- struct{}{}
	}
	if block != nil {
		<-block
	}
	return hc.SendResult{Turn: 1}, err
}

func (f *fakeWorkerAPI) Keys(_ context.Context, _ string, keys ...string) (hc.KeysResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keysCalls = append(f.keysCalls, keys...)
	return hc.KeysResult{Turn: 1}, f.keysErr
}

func (f *fakeWorkerAPI) Interrupt(context.Context, string) (hc.InterruptResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.interrupts++
	return f.interruptResult, f.interruptErr
}

func (f *fakeWorkerAPI) Kill(_ context.Context, address string) (hc.Terminal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kills++
	f.killed = append(f.killed, address)
	return hc.Terminal{State: f.killState}, f.killErr
}

func (f *fakeWorkerAPI) Rm(_ context.Context, address string) (hc.RemoveResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rms++
	f.removed = append(f.removed, address)
	return hc.RemoveResult{Removed: address}, f.rmErr
}

func (f *fakeWorkerAPI) List(context.Context) (hc.ListResult, error) {
	f.mu.Lock()
	f.lists++
	seq := f.seq
	terminals := append([]hc.Terminal(nil), f.terminal...)
	err := f.listErr
	started, block := f.listStarted, f.listBlock
	f.listStarted = nil
	f.mu.Unlock()
	if started != nil {
		started <- struct{}{}
	}
	if block != nil {
		<-block
	}
	return hc.ListResult{Seq: seq, Terminals: terminals}, err
}

func (f *fakeWorkerAPI) ListByLabels(ctx context.Context, labels map[string]string) (hc.ListResult, error) {
	result, err := f.List(ctx)
	if err != nil {
		return result, err
	}
	out := make([]hc.Terminal, 0, len(result.Terminals))
	for _, term := range result.Terminals {
		matched := true
		for key, want := range labels {
			if term.Labels[key] != want {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, term)
		}
	}
	result.Terminals = out
	return result, nil
}

func (f *fakeWorkerAPI) counts() (sends, interrupts, kills, rms, lists int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sendTexts), f.interrupts, f.kills, f.rms, f.lists
}

func (f *fakeWorkerAPI) lastForce() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sendForces) == 0 {
		return true
	}
	return f.sendForces[len(f.sendForces)-1]
}

// workerTestApp makes an App with one run and a fake hc behind its card.
func workerTestApp(t *testing.T, term hc.Terminal) (*App, *fakeWorkerAPI, chan func()) {
	t.Helper()
	a := New("")
	fake := &fakeWorkerAPI{seq: 2, terminal: []hc.Terminal{term}}
	a.hcWorker = fake
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{term}})
	if len(a.runs) != 1 {
		t.Fatalf("runs %+v", a.runs)
	}
	return a, fake, posted
}

// runPosted runs one UI-thread callback the controls posted.
func runWorkerPost(t *testing.T, posted chan func()) {
	t.Helper()
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("no UI callback arrived")
	}
}

func TestWorkerSendSuccessUsesNoForceAndReconciles(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, fake, posted := workerTestApp(t, term)

	r := a.runs[0]
	a.openWorkerSend(r)
	a.worker.send.text = "  fix the login  "
	a.sendWorkerMessage()
	runWorkerPost(t, posted) // the send's outcome

	sends, _, _, _, _ := fake.counts()
	if sends != 1 {
		t.Fatalf("send calls %d", sends)
	}
	if fake.lastForce() {
		t.Fatal("force must never be true")
	}
	fake.mu.Lock()
	text := fake.sendTexts[0]
	fake.mu.Unlock()
	if text != "fix the login" {
		t.Fatalf("text %q", text)
	}
	if a.worker.send.runID != "" {
		t.Fatal("a successful send should put the composer away")
	}
	if len(a.notices) != 1 || a.notices[0].isErr || !strings.Contains(a.notices[0].text, "Message sent") {
		t.Fatalf("notices %+v", a.notices)
	}

	runWorkerPost(t, posted) // the reconcile's snapshot
	if _, _, _, _, lists := fake.counts(); lists != 1 {
		t.Fatalf("reconcile calls %d", lists)
	}
	if _, ok := a.runByID(r.ID); !ok {
		t.Fatal("the run should still be listed after reconcile")
	}
}

func TestWorkerSendBlockedShowsRawErrorAndKeepsPopup(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, fake, posted := workerTestApp(t, term)

	blocked := &hc.RPCError{Code: -32000, Message: "blocked: permission prompt"}
	fake.mu.Lock()
	fake.sendErr = blocked
	fake.mu.Unlock()

	r := a.runs[0]
	a.openWorkerSend(r)
	a.worker.send.text = "y"
	a.sendWorkerMessage()
	runWorkerPost(t, posted)

	if fake.lastForce() {
		t.Fatal("a blocked send must never be forced")
	}
	if a.worker.send.runID == "" {
		t.Fatal("the composer stays open so the person can read the refusal")
	}
	if a.worker.send.err != blocked.Error() {
		t.Fatalf("composer error %q, want %q", a.worker.send.err, blocked.Error())
	}
	line, ok := a.workerLine(r.ID)
	if !ok || !line.isErr || line.text != blocked.Error() {
		t.Fatalf("card line %+v", line)
	}
	if len(a.notices) != 1 || !a.notices[0].isErr ||
		!strings.Contains(a.notices[0].text, blocked.Error()) {
		t.Fatalf("notices %+v", a.notices)
	}
	// The refusal did not change force for a retry either.
	a.sendWorkerMessage()
	runWorkerPost(t, posted)
	if fake.lastForce() {
		t.Fatal("retry after blocked must still not force")
	}
}

func TestWorkerSendPopupEnterSendsAndEscapeCancels(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, fake, posted := workerTestApp(t, term)
	a.openWorkerSend(a.runs[0])
	tt := ui.NewTester(a.View, float32(1200), float32(800))

	tt.Type("hello")
	tt.Key(0, ui.KeyEnter)
	runWorkerPost(t, posted)

	if fake.lastForce() {
		t.Fatal("force must never be true")
	}
	fake.mu.Lock()
	text := fake.sendTexts[0]
	fake.mu.Unlock()
	if text != "hello" {
		t.Fatalf("sent %q", text)
	}
	if a.worker.send.runID != "" {
		t.Fatal("Enter should put the composer away after sending")
	}
	runWorkerPost(t, posted) // reconcile

	a.openWorkerSend(a.runs[0])
	tt.Frame()
	tt.Type("not sent")
	tt.Key(0, ui.KeyEscape)
	if a.worker.send.runID != "" {
		t.Fatal("Escape should put the composer away")
	}
	fake.mu.Lock()
	sends := len(fake.sendTexts)
	fake.mu.Unlock()
	if sends != 1 {
		t.Fatalf("Escape sent a message: %d sends", sends)
	}
}

func TestInterruptRunShowsOutcome(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, fake, posted := workerTestApp(t, term)
	fake.mu.Lock()
	fake.interruptResult = hc.InterruptResult{Key: "ctrl+c", Outcome: "stopped"}
	fake.mu.Unlock()

	a.interruptRun(a.runs[0])
	runWorkerPost(t, posted)

	if _, interrupts, _, _, _ := fake.counts(); interrupts != 1 {
		t.Fatalf("interrupt calls %d", interrupts)
	}
	line, ok := a.workerLine(a.runs[0].ID)
	if !ok || line.isErr || !strings.Contains(line.text, "stopped") {
		t.Fatalf("line %+v", line)
	}
	runWorkerPost(t, posted) // reconcile
}

// TestPressRunKeysForwardsShortcutToLiveRun covers the run card's shortcut
// buttons: the live run's worker receives exactly the named keys.
func TestPressRunKeysForwardsShortcutToLiveRun(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, fake, posted := workerTestApp(t, term)
	runID := term.Labels["jijm.run"]

	if err := a.pressRunKeys(a.runs[0], "esc", "ctrl+c"); err != nil {
		t.Fatalf("pressRunKeys: %v", err)
	}
	runWorkerPost(t, posted) // the keys' outcome

	fake.mu.Lock()
	got := append([]string(nil), fake.keysCalls...)
	fake.mu.Unlock()
	if !reflect.DeepEqual(got, []string{"esc", "ctrl+c"}) {
		t.Fatalf("worker keys = %v", got)
	}
	if line, ok := a.workerLine(runID); ok {
		t.Fatalf("a successful press left a line: %+v", line)
	}
	runWorkerPost(t, posted) // reconcile
}

// TestPressRunKeysRejectsNonLiveRun covers runs that can no longer be typed
// into: hc must not be called.
func TestPressRunKeysRejectsNonLiveRun(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	term.State = "finished"
	term.Status = nil
	a, fake, _ := workerTestApp(t, term)

	if err := a.pressRunKeys(a.runs[0], "enter"); !errors.Is(err, remote.ErrUnknownRun) {
		t.Fatalf("finished run error = %v, want remote.ErrUnknownRun", err)
	}
	fake.mu.Lock()
	calls := len(fake.keysCalls)
	fake.mu.Unlock()
	if calls != 0 {
		t.Fatalf("hc keys called %d times", calls)
	}
}

func TestKillNeedsConfirmationAndCancelCallsNothing(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, fake, posted := workerTestApp(t, term)
	fake.mu.Lock()
	fake.killState = "finished"
	fake.mu.Unlock()

	r := a.runs[0]
	a.requestRunKill(r)
	if a.worker.confirm.runID != r.ID || a.worker.confirm.kind != "kill" {
		t.Fatalf("confirm %+v", a.worker.confirm)
	}
	a.cancelRunConfirm()
	if a.worker.confirm.runID != "" {
		t.Fatalf("confirm after cancel %+v", a.worker.confirm)
	}
	if _, _, kills, _, _ := fake.counts(); kills != 0 {
		t.Fatalf("cancel called kill %d times", kills)
	}

	a.requestRunKill(r)
	a.confirmRunAction()
	runWorkerPost(t, posted)
	if _, _, kills, _, _ := fake.counts(); kills != 1 {
		t.Fatalf("kill calls %d", kills)
	}
	line, ok := a.workerLine(r.ID)
	if !ok || line.isErr || !strings.Contains(line.text, "finished") {
		t.Fatalf("line %+v", line)
	}
	runWorkerPost(t, posted) // reconcile
}

func TestRemoveIsDisabledWhileLive(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, fake, _ := workerTestApp(t, term)

	a.requestRunRm(a.runs[0])
	if a.worker.confirm.runID != "" {
		t.Fatalf("a live run must not offer rm: %+v", a.worker.confirm)
	}
	a.rmRun(a.runs[0])
	if _, _, _, rms, _ := fake.counts(); rms != 0 {
		t.Fatalf("rm calls %d", rms)
	}
}

func TestRemoveFinishedNeedsConfirmation(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	term.State = "finished"
	term.Status = nil
	a, fake, posted := workerTestApp(t, term)

	r := a.runs[0]
	a.requestRunRm(r)
	if a.worker.confirm.kind != "rm" {
		t.Fatalf("confirm %+v", a.worker.confirm)
	}
	a.cancelRunConfirm()
	if _, _, _, rms, _ := fake.counts(); rms != 0 {
		t.Fatalf("cancel called rm %d times", rms)
	}

	a.requestRunRm(r)
	a.confirmRunAction()
	runWorkerPost(t, posted)
	if _, _, _, rms, _ := fake.counts(); rms != 1 {
		t.Fatalf("rm calls %d", rms)
	}
	if len(a.notices) != 1 || a.notices[0].isErr || !strings.Contains(a.notices[0].text, "t7") {
		t.Fatalf("notices %+v", a.notices)
	}
	runWorkerPost(t, posted) // reconcile
}

func TestWorkerActionFailuresAreNotSilent(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, fake, posted := workerTestApp(t, term)
	fake.mu.Lock()
	fake.killErr = errors.New("kill refused")
	fake.listErr = errors.New("list down")
	fake.mu.Unlock()

	r := a.runs[0]
	a.requestRunKill(r)
	a.confirmRunAction()
	runWorkerPost(t, posted)

	line, ok := a.workerLine(r.ID)
	if !ok || !line.isErr || !strings.Contains(line.text, "kill refused") {
		t.Fatalf("line %+v", line)
	}
	if len(a.notices) != 1 || !a.notices[0].isErr ||
		!strings.Contains(a.notices[0].text, "kill refused") {
		t.Fatalf("notices %+v", a.notices)
	}

	runWorkerPost(t, posted) // the failed reconcile
	found := false
	for _, n := range a.notices {
		if n.isErr && strings.Contains(n.text, "Failed to refresh run list") {
			found = true
		}
	}
	if !found {
		t.Fatalf("reconcile failure is silent: %+v", a.notices)
	}
}

func TestRunCardRendersWorkerControlsAndTooltips(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, _, _ := workerTestApp(t, term)
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	if err := tt.Click("run card fix-auth"); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{
		"refresh worker screen", "send worker message", "interrupt worker", "more worker actions",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("missing control %q in %q", label, tt.Texts())
		}
	}
	// Destructive and terminal actions live in the More menu now, not on
	// the card's action row.
	for _, gone := range []string{
		"kill worker", "remove worker", "remove needs kill", "open worker terminal",
		"enter worker", "escape worker",
	} {
		if _, ok := tt.Find(gone); ok {
			t.Errorf("control %q is still drawn outside the menu", gone)
		}
	}

	tip := func(label, want string) {
		t.Helper()
		rect, ok := tt.Find(label)
		if !ok {
			t.Fatalf("no %q", label)
		}
		tt.MoveTo(ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2})
		tt.Advance(700 * time.Millisecond)
		tt.Frame()
		if !tt.HasText(want) {
			t.Errorf("tooltip %q missing for %q: %q", want, label, tt.Texts())
		}
	}
	tip("send worker message", "Send message")
	tip("more worker actions", "More actions")
}

// TestReconcileRunsDropsStaleSnapshot covers the control's run-list
// refresh: a list older than the projection must not replace it, while a
// newer one does.
func TestReconcileRunsDropsStaleSnapshot(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, fake, posted := workerTestApp(t, term)

	stale := workingTerminal("t9", "stale", "claude", "fedcba9876543210")
	stale.State = "finished"
	fake.mu.Lock()
	fake.seq = 0 // older than the seq 1 the fixture applied
	fake.terminal = []hc.Terminal{stale}
	fake.mu.Unlock()

	a.reconcileRuns()
	runWorkerPost(t, posted)

	if a.state.Seq != 1 {
		t.Fatalf("stale snapshot replaced the state: seq %d", a.state.Seq)
	}
	if _, ok := a.runByID(term.Labels["jijm.run"]); !ok {
		t.Fatalf("the current run disappeared: %+v", a.runs)
	}
	if _, ok := a.runByID(stale.Labels["jijm.run"]); ok {
		t.Fatalf("the stale run was applied: %+v", a.runs)
	}

	fresh := workingTerminal("t8", "fresh", "claude", "0011223344556677")
	fake.mu.Lock()
	fake.seq = 2
	fake.terminal = []hc.Terminal{fresh}
	fake.mu.Unlock()

	a.reconcileRuns()
	runWorkerPost(t, posted)

	if a.state.Seq != 2 {
		t.Fatalf("newer snapshot dropped: seq %d", a.state.Seq)
	}
	if _, ok := a.runByID(fresh.Labels["jijm.run"]); !ok {
		t.Fatalf("the newer run was not applied: %+v", a.runs)
	}
}

// TestReconcileRunsDropsResultFromReplacedClient covers a reconnect that
// replaces the client while a control's list is in flight.
func TestReconcileRunsDropsResultFromReplacedClient(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, fake, posted := workerTestApp(t, term)

	started := make(chan struct{}, 1)
	block := make(chan struct{})
	fake.mu.Lock()
	fake.listStarted = started
	fake.listBlock = block
	fake.mu.Unlock()

	a.reconcileRuns()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the list never started")
	}

	// The client is replaced while the old one's list is outstanding.
	a.hcWorker = &fakeWorkerAPI{seq: 9}
	close(block)
	runWorkerPost(t, posted)

	if a.state.Seq != 1 {
		t.Fatalf("a replaced client's list was applied: seq %d", a.state.Seq)
	}
	if _, ok := a.runByID(term.Labels["jijm.run"]); !ok {
		t.Fatalf("the current run disappeared: %+v", a.runs)
	}
}

// listTransport answers terminal.list with a configurable snapshot so a
// test can drive the periodic reconcile with a real hc client.
type listTransport struct {
	mu        sync.Mutex
	seq       uint64
	terminals []hc.Terminal
}

func (f *listTransport) set(seq uint64, terminals ...hc.Terminal) {
	f.mu.Lock()
	f.seq, f.terminals = seq, terminals
	f.mu.Unlock()
}

func (f *listTransport) Connect(context.Context) (io.ReadWriteCloser, error) {
	client, server := net.Pipe()
	go f.serve(server)
	return client, nil
}

func (f *listTransport) serve(conn net.Conn) {
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		var req struct {
			ID     uint64 `json:"id"`
			Method string `json:"method"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			return
		}
		switch req.Method {
		case "events.subscribe":
			f.respond(conn, req.ID, map[string]any{"seq": 0, "terminals": []any{}})
		case "terminal.list":
			f.mu.Lock()
			seq := f.seq
			terminals := append([]hc.Terminal(nil), f.terminals...)
			f.mu.Unlock()
			f.respond(conn, req.ID, map[string]any{"seq": seq, "terminals": terminals})
		default:
			f.respondError(conn, req.ID, "unexpected")
		}
	}
}

func (f *listTransport) respond(conn net.Conn, id uint64, result any) {
	raw, _ := json.Marshal(result)
	line, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": json.RawMessage(raw)})
	_, _ = conn.Write(append(line, '\n'))
}

func (f *listTransport) respondError(conn net.Conn, id uint64, message string) {
	line, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": -32000, "message": message},
	})
	_, _ = conn.Write(append(line, '\n'))
}

// drainWorkerPosts runs every queued UI callback and waits for a quiet
// moment, so refresh goroutines from one reconcile cannot be mistaken for
// the next one's snapshot.
func drainWorkerPosts(posted chan func()) {
	for {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(100 * time.Millisecond):
			return
		}
	}
}

// TestReconcileTickDropsStaleSnapshot covers the 30s loop's tick: older
// and out-of-order lists are dropped, newer ones are applied.
func TestReconcileTickDropsStaleSnapshot(t *testing.T) {
	tr := &listTransport{}
	client := startFakeHC(t, tr)

	a := New("")
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	a.hc = client
	a.machinesLoaded = true
	a.docsOverride = newMemDocStore()

	current := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a.applySnapshot(hc.Snapshot{Seq: 5, Terminals: []hc.Terminal{current}})

	stale := workingTerminal("t9", "stale", "claude", "fedcba9876543210")
	tr.set(3, stale)
	a.reconcileTick(context.Background())
	runWorkerPost(t, posted)

	if a.state.Seq != 5 {
		t.Fatalf("stale tick replaced the state: seq %d", a.state.Seq)
	}
	if _, ok := a.runByID(current.Labels["jijm.run"]); !ok {
		t.Fatalf("the current run disappeared: %+v", a.runs)
	}
	if _, ok := a.runByID(stale.Labels["jijm.run"]); ok {
		t.Fatalf("the stale tick was applied: %+v", a.runs)
	}

	fresh := workingTerminal("t8", "fresh", "claude", "0011223344556677")
	tr.set(6, fresh)
	drainWorkerPosts(posted)
	a.reconcileTick(context.Background())
	runWorkerPost(t, posted)

	if a.state.Seq != 6 {
		t.Fatalf("newer tick dropped: seq %d", a.state.Seq)
	}
	if _, ok := a.runByID(fresh.Labels["jijm.run"]); !ok {
		t.Fatalf("the newer tick was not applied: %+v", a.runs)
	}
}

// TestWorkerSendStaysBusyUntilRPCResolves covers Escape while the send RPC
// is outstanding: the composer closes, but the run's lock stays held so no
// other control can race the send.
func TestWorkerSendStaysBusyUntilRPCResolves(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, fake, posted := workerTestApp(t, term)

	started := make(chan struct{}, 1)
	block := make(chan struct{})
	fake.mu.Lock()
	fake.sendStarted = started
	fake.sendBlock = block
	fake.mu.Unlock()

	r := a.runs[0]
	a.openWorkerSend(r)
	a.worker.send.text = "hello"
	a.sendWorkerMessage()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the send never started")
	}
	if !a.workerBusy(r.ID) {
		t.Fatal("the send did not take the run's lock")
	}
	if !a.worker.send.busy {
		t.Fatal("the composer should show the send in flight")
	}

	a.cancelWorkerSend()
	if a.worker.send.runID != "" {
		t.Fatal("Escape must put the composer away")
	}
	if !a.workerBusy(r.ID) {
		t.Fatal("closing the composer cleared the in-flight lock")
	}

	// A concurrent kill must be refused while the send is outstanding.
	a.killRun(r)
	if _, _, kills, _, _ := fake.counts(); kills != 0 {
		t.Fatalf("kill ran during a send: %d", kills)
	}

	close(block)
	runWorkerPost(t, posted) // the send's outcome

	if a.workerBusy(r.ID) {
		t.Fatal("the lock must clear when the RPC resolves")
	}
	if a.worker.send.runID != "" {
		t.Fatal("a stale reply must not reopen the composer")
	}
	if len(a.notices) != 1 || a.notices[0].isErr ||
		!strings.Contains(a.notices[0].text, "Message sent") {
		t.Fatalf("notices %+v", a.notices)
	}
	runWorkerPost(t, posted) // reconcile
}

// TestKillConfirmationReportsRunNoLongerLive covers a run that leaves live
// between the confirmation and the click: the click must not vanish.
func TestKillConfirmationReportsRunNoLongerLive(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, fake, _ := workerTestApp(t, term)

	r := a.runs[0]
	a.requestRunKill(r)
	if a.worker.confirm.runID != r.ID {
		t.Fatalf("confirm %+v", a.worker.confirm)
	}

	done := term
	done.State = "finished"
	done.Status = nil
	a.applySnapshot(hc.Snapshot{Seq: 2, Terminals: []hc.Terminal{done}})

	a.confirmRunAction()

	if _, _, kills, _, _ := fake.counts(); kills != 0 {
		t.Fatalf("kill ran after the run finished: %d", kills)
	}
	line, ok := a.workerLine(r.ID)
	if !ok || !strings.Contains(line.text, "no longer running") {
		t.Fatalf("kill no-op was silent: line %+v", line)
	}
	if len(a.notices) != 1 || !strings.Contains(a.notices[0].text, "no longer running") {
		t.Fatalf("notices %+v", a.notices)
	}
}

// TestRemoveConfirmationReportsRunStillLive covers a run that comes back
// live between the confirmation and the click.
func TestRemoveConfirmationReportsRunStillLive(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	term.State = "finished"
	term.Status = nil
	a, fake, _ := workerTestApp(t, term)

	r := a.runs[0]
	if r.State != "finished" {
		t.Fatalf("fixture run %+v", r)
	}
	a.requestRunRm(r)
	if a.worker.confirm.kind != "rm" {
		t.Fatalf("confirm %+v", a.worker.confirm)
	}

	live := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a.applySnapshot(hc.Snapshot{Seq: 2, Terminals: []hc.Terminal{live}})

	a.confirmRunAction()

	if _, _, _, rms, _ := fake.counts(); rms != 0 {
		t.Fatalf("rm ran on a live run: %d", rms)
	}
	line, ok := a.workerLine(r.ID)
	if !ok || !line.isErr || !strings.Contains(line.text, "still running") {
		t.Fatalf("rm no-op was silent: line %+v", line)
	}
	if len(a.notices) != 1 || !strings.Contains(a.notices[0].text, "still running") {
		t.Fatalf("notices %+v", a.notices)
	}
}

// TestWorkerReconcileIsNotAReconnect covers the run-list refresh after a
// control: it replaces the terminal projection only. Treating it as a
// reconnect would re-read both documents and reset the notification seed.
func TestWorkerReconcileIsNotAReconnect(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, _, posted := workerTestApp(t, term)
	docs := &gatedDocStore{DocStore: newMemDocStore()}
	a.docsOverride = docs
	a.notifySeeded = true
	a.notified["t7|1|done"] = true

	r := a.runs[0]
	a.openWorkerSend(r)
	a.worker.send.text = "fix the login"
	a.sendWorkerMessage()
	runWorkerPost(t, posted) // the control's outcome
	runWorkerPost(t, posted) // the reconcile snapshot

	if _, ok := a.notified["t7|1|done"]; !ok {
		t.Fatal("the reconcile reset the notification seed like a reconnect")
	}
	// A reconnect would have started project and chat reads; give their
	// goroutines a chance to reach the store before checking.
	time.Sleep(50 * time.Millisecond)
	if gets := docs.getCount(); gets != 0 {
		t.Fatalf("the reconcile re-read %d documents like a reconnect", gets)
	}
}
