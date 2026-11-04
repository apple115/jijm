package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// fakeWorkerAPI records the run-card controls' hc calls. It is safe for
// the goroutines the controls start.
type fakeWorkerAPI struct {
	mu sync.Mutex

	sendTexts  []string
	sendForces []bool
	sendErr    error

	keysCalls []string
	keysErr   error

	interrupts      int
	interruptResult hc.InterruptResult
	interruptErr    error

	kills     int
	killState string
	killErr   error

	rms   int
	rmErr error

	lists    int
	listErr  error
	seq      uint64
	terminal []hc.Terminal
}

func (f *fakeWorkerAPI) Send(_ context.Context, _ string, text string, force bool) (hc.SendResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendTexts = append(f.sendTexts, text)
	f.sendForces = append(f.sendForces, force)
	return hc.SendResult{Turn: 1}, f.sendErr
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

func (f *fakeWorkerAPI) Kill(context.Context, string) (hc.Terminal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kills++
	return hc.Terminal{State: f.killState}, f.killErr
}

func (f *fakeWorkerAPI) Rm(context.Context, string) (hc.RemoveResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rms++
	return hc.RemoveResult{Removed: "t7"}, f.rmErr
}

func (f *fakeWorkerAPI) List(context.Context) (hc.ListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists++
	return hc.ListResult{Seq: f.seq, Terminals: f.terminal}, f.listErr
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
	if a.worker.send.open {
		t.Fatal("a successful send should close the popup")
	}
	if len(a.notices) != 1 || a.notices[0].isErr || !strings.Contains(a.notices[0].text, "已发送") {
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
	if !a.worker.send.open {
		t.Fatal("the popup stays open so the person can read the refusal")
	}
	if a.worker.send.err != blocked.Error() {
		t.Fatalf("popup error %q, want %q", a.worker.send.err, blocked.Error())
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
	tt := ui.NewTester(a.View, 1200, 800)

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
	if a.worker.send.open {
		t.Fatal("Enter should close the popup after sending")
	}
	runWorkerPost(t, posted) // reconcile

	a.openWorkerSend(a.runs[0])
	tt.Frame()
	tt.Type("not sent")
	tt.Key(0, ui.KeyEscape)
	if a.worker.send.open {
		t.Fatal("Escape should close the popup")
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
		if n.isErr && strings.Contains(n.text, "刷新 run 列表失败") {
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
	tt := ui.NewTester(a.View, 1200, 800)
	if err := tt.Click("run card fix-auth"); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{
		"send worker message", "interrupt worker", "kill worker",
		"remove worker", "remove needs kill", "open worker terminal",
		"enter worker", "escape worker",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("missing control %q in %q", label, tt.Texts())
		}
	}
	// The disabled rm button cannot show its own tip, so the lock glyph
	// beside it carries the reason.
	if _, ok := tt.Find("remove needs kill"); !ok {
		t.Fatal("missing the rm-disabled explanation")
	}

	tip := func(label, want string) {
		t.Helper()
		rect, ok := tt.Find(label)
		if !ok {
			t.Fatalf("no %q", label)
		}
		tt.Move(rect.X+rect.W/2, rect.Y+rect.H/2)
		tt.Advance(700 * time.Millisecond)
		tt.Frame()
		if !tt.HasText(want) {
			t.Errorf("tooltip %q missing for %q: %q", want, label, tt.Texts())
		}
	}
	tip("send worker message", "发送消息")
	tip("kill worker", "结束 worker")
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
