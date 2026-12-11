package app

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/doc"
	"jijm/internal/remote"
)

// testUILoop stands in for the window's UI thread. Every App callback posted
// through a.post runs in order on one goroutine, so App state is touched by
// exactly one goroutine like the real window.
type testUILoop struct {
	a      *App
	ui     chan func()
	quit   chan struct{}
	done   chan struct{}
	stopMu sync.Mutex
}

func newTestUILoop(a *App) *testUILoop {
	loop := &testUILoop{
		a:    a,
		ui:   make(chan func(), 256),
		quit: make(chan struct{}),
		done: make(chan struct{}),
	}
	a.post = func(fn func()) {
		if fn == nil {
			return
		}
		select {
		case loop.ui <- fn:
		case <-loop.quit:
		}
	}
	go func() {
		defer close(loop.done)
		for {
			select {
			case <-loop.quit:
				return
			case fn := <-loop.ui:
				fn()
			}
		}
	}()
	return loop
}

// do runs fn on the UI loop and waits for it to return.
func (l *testUILoop) do(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	if !l.post(func() {
		defer close(done)
		fn()
	}) {
		t.Fatal("the test UI loop is stopped")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the UI callback never ran")
	}
}

func (l *testUILoop) post(fn func()) bool {
	select {
	case l.ui <- fn:
		return true
	case <-l.quit:
		return false
	}
}

func (l *testUILoop) stop() {
	l.stopMu.Lock()
	defer l.stopMu.Unlock()
	select {
	case <-l.quit:
	default:
		close(l.quit)
		<-l.done
	}
}

// waitFor polls cond until it holds or the deadline passes.
func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func expectTurn(t *testing.T, orch *fakeOrch, want string) {
	t.Helper()
	select {
	case got := <-orch.turns:
		if got != want {
			t.Fatalf("turn = %q, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("no turn reached the orchestrator, want %q", want)
	}
}

func expectNoTurn(t *testing.T, orch *fakeOrch) {
	t.Helper()
	select {
	case got := <-orch.turns:
		t.Fatalf("unexpected turn %q", got)
	case <-time.After(100 * time.Millisecond):
	}
}

// chatItemExecForTest reads one item's executor state under the service lock.
func chatItemExecForTest(t *testing.T, svc *localDocsService, chatID, itemID string) (state string, attempt int, errText string) {
	t.Helper()
	chat, err := svc.ChatDoc(chatID)
	if err != nil {
		t.Fatalf("load chat %s: %v", chatID, err)
	}
	if chat.Items[itemID] == nil {
		t.Fatalf("item %s is not in chat %s", itemID, chatID)
	}
	item := chat.Items[itemID]
	if item.Exec == nil {
		return "", 0, ""
	}
	return item.Exec.State, item.Exec.Attempt, item.Exec.Error
}

func adoptWorkspaceID(t *testing.T, svc *localDocsService, id string) {
	t.Helper()
	if svc.WorkspaceID() == id {
		return
	}
	if err := svc.AdoptWorkspace(id); err != nil {
		t.Fatalf("adopt workspace id %q: %v", id, err)
	}
}

func mustWorkspaceOpForTest(t *testing.T, device string, seq uint64, typ string, payload any) doc.Op {
	t.Helper()
	op, err := doc.NewOp("workspace", device, seq, doc.HLC{MS: int64(1000 + seq)}, typ, payload)
	if err != nil {
		t.Fatalf("build %s op: %v", typ, err)
	}
	return op
}

func appendChatText(t *testing.T, svc *localDocsService, chatID, itemID string, kind ChatKind, text string) {
	t.Helper()
	if _, err := svc.AppendChatItem(chatID, ChatItem{
		DocID: itemID, Kind: kind, Text: text, Time: time.Now(),
	}); err != nil {
		t.Fatalf("AppendChatItem(%s, %s): %v", chatID, itemID, err)
	}
}

func chatTextCounts(t *testing.T, svc *localDocsService, chatID string) map[string]int {
	t.Helper()
	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems(%s): %v", chatID, err)
	}
	counts := make(map[string]int, len(items))
	for _, item := range items {
		counts[item.Text]++
	}
	return counts
}

func dialAppBlobClient(t *testing.T, addr, fingerprint string, device remote.Device) *remote.Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := remote.Dial(ctx, remote.ClientConfig{
		Addrs:           []string{addr},
		CertFingerprint: fingerprint,
		DeviceID:        device.ID,
		DeviceName:      device.Name,
		PSK:             device.PSK,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// appendAssistant seeds one assistant row on a chat, the way a transcript
// replay or a host projection lands it: the id is the message uuid plus its
// block index, so a repeated frame updates that row instead of adding one.
// Tests use it to put words on screen that the file and reference chips are
// derived from.
func (a *App) appendAssistant(id, text string) {
	if c := a.active(); c != nil {
		a.appendAssistantFor(c, id, text)
	}
}

func (a *App) appendAssistantFor(c *chatState, id, text string) {
	text = strings.TrimSpace(text)
	if c == nil || text == "" {
		return
	}
	if id == "" {
		c.seq++
		id = fmt.Sprintf("as:%d", c.seq)
	}
	for i := range c.items {
		if c.items[i].ID == id && c.items[i].Kind == ChatAssistant {
			c.items[i].Text = text
			c.items[i].Files = chatAssistantFiles(c, text)
			c.touchItems()
			a.mirrorActive(c)
			return
		}
	}
	a.appendChatItem(c, ChatItem{ID: id, Kind: ChatAssistant, Text: text})
}
