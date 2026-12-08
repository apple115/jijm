package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// This file covers the desktop's manual retry (spec 7.6 item.retry, spec 9
// Error/Interrupted -> Queued): the document writer a client shares with the
// phone, and the person's-row affordance in a remote chat.

// newRetryDocChat opens one document service with one person's row in a
// terminal exec state.
func newRetryDocChat(t *testing.T, state string, attempt int) (*localDocsService, string, string) {
	t.Helper()
	svc := mustOpenLocalDocs(t, t.TempDir())
	const chatID = "abcdef31"
	writeLocalChats(t, svc, []Chat{{ID: chatID, Title: "retry chat", Created: 1762764000}})
	itemID, err := svc.AppendChatItem(chatID, ChatItem{Kind: ChatUser, Text: "帮我修登录"})
	if err != nil {
		t.Fatalf("AppendChatItem: %v", err)
	}
	if err := svc.SetChatItemExec(chatID, itemID, state, svc.DeviceID(), attempt, "sidecar exited"); err != nil {
		t.Fatalf("SetChatItemExec(%s): %v", state, err)
	}
	return svc, chatID, itemID
}

// TestRetryChatItemWritesDocumentOp pins the op a client writes: item.retry
// with the next attempt, which the bound host consumes, and never a copy of
// the message.
func TestRetryChatItemWritesDocumentOp(t *testing.T) {
	svc, chatID, itemID := newRetryDocChat(t, "error", 1)

	attempt, err := svc.RetryChatItem(chatID, itemID)
	if err != nil {
		t.Fatalf("RetryChatItem: %v", err)
	}
	if attempt != 2 {
		t.Fatalf("retry attempt = %d, want 2", attempt)
	}
	state, exists, err := svc.ChatItemExec(chatID, itemID)
	if err != nil || !exists || state != "queued" {
		t.Fatalf("exec after retry = %q exists=%v err=%v, want queued", state, exists, err)
	}
	item := chatDocItemForTest(t, svc, chatID, itemID)
	if item.Exec == nil || item.Exec.Attempt != 2 {
		t.Fatalf("exec = %+v, want attempt 2", item.Exec)
	}
	if item.Exec.Error != "sidecar exited" {
		t.Fatalf("retry dropped the failure reason: %+v", item.Exec)
	}

	if err := svc.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	ops := readChatOpsFile(t, svc.Dir(), chatID)
	last := ops[len(ops)-1]
	if last.Type != "item.retry" {
		t.Fatalf("last op = %q, want item.retry", last.Type)
	}
	if last.Device != svc.DeviceID() {
		t.Fatalf("retry op device = %q, want the clicking device %q", last.Device, svc.DeviceID())
	}
	var payload struct {
		ItemID  string `json:"item_id"`
		Attempt int    `json:"attempt"`
	}
	if err := json.Unmarshal(last.Payload, &payload); err != nil {
		t.Fatalf("decode item.retry: %v", err)
	}
	if payload.ItemID != itemID || payload.Attempt != 2 {
		t.Fatalf("item.retry payload = %+v, want item %s attempt 2", payload, itemID)
	}

	// The row is already queued: a second click writes no op, so one failed
	// message cannot produce two turns.
	before := len(readChatOpsFile(t, svc.Dir(), chatID))
	attempt, err = svc.RetryChatItem(chatID, itemID)
	if err != nil || attempt != 0 {
		t.Fatalf("second retry = %d err=%v, want no op", attempt, err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if after := len(readChatOpsFile(t, svc.Dir(), chatID)); after != before {
		t.Fatalf("a second retry wrote an op: %d -> %d", before, after)
	}
}

// TestRetryChatItemRefusesRowsTheHostOwns covers the state gate: only a
// failed or interrupted row may be retried. A row in flight, finished, or
// never recorded is left exactly as it is.
func TestRetryChatItemRefusesRowsTheHostOwns(t *testing.T) {
	for _, tc := range []struct {
		state   string
		attempt int
	}{
		{"queued", 1},
		{"waiting_blob", 1},
		{"running", 1},
		{"done", 1},
	} {
		t.Run(tc.state, func(t *testing.T) {
			svc, chatID, itemID := newRetryDocChat(t, tc.state, tc.attempt)
			if err := svc.Flush(context.Background()); err != nil {
				t.Fatalf("Flush: %v", err)
			}
			before := len(readChatOpsFile(t, svc.Dir(), chatID))
			attempt, err := svc.RetryChatItem(chatID, itemID)
			if err != nil || attempt != 0 {
				t.Fatalf("retry of %s = %d err=%v, want no op", tc.state, attempt, err)
			}
			if err := svc.Flush(context.Background()); err != nil {
				t.Fatalf("Flush: %v", err)
			}
			if after := len(readChatOpsFile(t, svc.Dir(), chatID)); after != before {
				t.Fatalf("retry of %s wrote an op: %d -> %d", tc.state, before, after)
			}
			if state, _, _ := svc.ChatItemExec(chatID, itemID); state != tc.state {
				t.Fatalf("state after refused retry = %q, want %q", state, tc.state)
			}
		})
	}

	// An interrupted row is retryable like a failed one.
	svc, chatID, itemID := newRetryDocChat(t, "interrupted", 3)
	if attempt, err := svc.RetryChatItem(chatID, itemID); err != nil || attempt != 4 {
		t.Fatalf("retry of interrupted = %d err=%v, want attempt 4", attempt, err)
	}

	// A row that is not in this document cannot be retried.
	if _, err := svc.RetryChatItem(chatID, "9999999999999999"); err == nil {
		t.Fatal("retry of an unknown item succeeded")
	}
}

// newRetryUIFixture builds the active chat for the row affordance tests. A
// remote chat is bound to another host; a local one keeps this device.
func newRetryUIFixture(t *testing.T, hostID, state string) (*App, *localDocsService, *chatState, string) {
	t.Helper()
	a, svc, c, _ := newChatDocsHarness(t)
	writeLocalChats(t, svc, []Chat{{
		ID: c.meta.ID, Title: c.meta.Title, HostID: hostID,
		Created: c.meta.Created, Updated: c.meta.Updated,
	}})
	c.meta.HostID = hostID
	itemID, err := svc.AppendChatItem(c.meta.ID, ChatItem{Kind: ChatUser, Text: "帮我修登录"})
	if err != nil {
		t.Fatalf("AppendChatItem: %v", err)
	}
	if err := svc.SetChatItemExec(c.meta.ID, itemID, state, hostID, 1, "sidecar exited"); err != nil {
		t.Fatalf("SetChatItemExec(%s): %v", state, err)
	}
	c.items = []ChatItem{{
		ID: docRowPrefix + itemID, DocID: itemID, Kind: ChatUser, Text: "帮我修登录",
		ExecState: state, ExecAttempt: 1, ExecError: "sidecar exited",
	}}
	// a.chat is the slice the transcript draws.
	a.chat = c.items
	return a, svc, c, itemID
}

// TestRemoteChatRowOffersRetryForFailures covers the one action: a failed or
// interrupted person's row in a remote chat offers 重试, a row in flight does
// not, and a local chat keeps its unadorned rows.
func TestRemoteChatRowOffersRetryForFailures(t *testing.T) {
	for _, tc := range []struct {
		hostID string
		state  string
		want   bool
	}{
		{remoteHostTestID, "error", true},
		{remoteHostTestID, "interrupted", true},
		{remoteHostTestID, "queued", false},
		{remoteHostTestID, "running", false},
		{remoteHostTestID, "done", false},
		{"", "error", false},
	} {
		t.Run(tc.hostID+"/"+tc.state, func(t *testing.T) {
			a, _, _, _ := newRetryUIFixture(t, tc.hostID, tc.state)
			tt := ui.NewTester(a.View, float32(1100), float32(720))
			_, found := tt.Find("retry message")
			if found != tc.want {
				t.Fatalf("retry shown = %v, want %v (texts %q)", found, tc.want, tt.Texts())
			}
		})
	}
}

// TestRemoteChatHidesNormalStateWords covers the quiet default: progress and
// completion leave nothing under the message; only a failure earns a word.
func TestRemoteChatHidesNormalStateWords(t *testing.T) {
	for _, state := range []string{"queued", "waiting_blob", "running", "done"} {
		t.Run(state, func(t *testing.T) {
			a, _, _, itemID := newRetryUIFixture(t, remoteHostTestID, state)
			tt := ui.NewTester(a.View, float32(1100), float32(720))
			if _, found := tt.Find("message state " + docRowPrefix + itemID); found {
				t.Fatalf("%s row still draws a state line: %q", state, tt.Texts())
			}
			for _, word := range []string{"完成", "排队中", "运行中", "等待附件", "待同步", "等待 host", "连接中"} {
				if tt.HasText(word) {
					t.Fatalf("%s row still shows %q: %q", state, word, tt.Texts())
				}
			}
		})
	}
}

// TestRemoteChatFailedWordIsTheRetry covers the one control: the failure word
// itself is the button, and no separate 重试 is drawn.
func TestRemoteChatFailedWordIsTheRetry(t *testing.T) {
	a, _, _, _ := newRetryUIFixture(t, remoteHostTestID, "error")
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	if _, ok := tt.Find("retry message"); !ok {
		t.Fatalf("the failure word is not the retry control: %q", tt.Texts())
	}
	if !tt.HasText("失败") {
		t.Fatalf("the failure word is missing: %q", tt.Texts())
	}
	if tt.HasText("重试") {
		t.Fatalf("a separate retry word is still drawn: %q", tt.Texts())
	}
}

// TestUndeliveredWordIsTheResend covers the same rule for a lost turn: 未送达
// is the button and no separate 重发 is drawn.
func TestUndeliveredWordIsTheResend(t *testing.T) {
	a, _, _, _ := newRetryUIFixture(t, "", "queued")
	a.chat[0].Undelivered = true
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	if _, ok := tt.Find("resend message"); !ok {
		t.Fatalf("the undelivered word is not the resend control: %q", tt.Texts())
	}
	if !tt.HasText("Not sent") && !tt.HasText("未送达") {
		t.Fatalf("the undelivered word is missing: %q", tt.Texts())
	}
	if tt.HasText("重发") {
		t.Fatalf("a separate resend word is still drawn: %q", tt.Texts())
	}
}

// TestRemoteChatRetryOfflineHostSaysSo covers the offline host: the click
// writes no retry and leaves a clear notice, like an approval the desktop
// cannot deliver, instead of failing silently.
func TestRemoteChatRetryOfflineHostSaysSo(t *testing.T) {
	a, svc, c, itemID := newRetryUIFixture(t, remoteHostTestID, "error")
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	if _, ok := tt.Find("retry message"); !ok {
		t.Fatalf("no retry control: %q", tt.Texts())
	}
	if err := tt.Click("retry message"); err != nil {
		t.Fatalf("click retry: %v", err)
	}

	var notice string
	for _, item := range c.items {
		if item.Kind == ChatNotice && strings.Contains(item.Text, "host 未连接，无法重试") {
			notice = item.Text
		}
	}
	if notice == "" {
		t.Fatalf("no offline notice in %+v", c.items)
	}
	if state, _, err := svc.ChatItemExec(c.meta.ID, itemID); err != nil || state != "error" {
		t.Fatalf("exec after offline retry = %q err=%v, want the failure untouched", state, err)
	}
}

// TestRemoteChatRetryWritesOpForAnOnlineHost covers the gate's other half: an
// online host gets a real item.retry through the chat document. The op is the
// same one the phone writes; no live chat.retry call exists.
func TestRemoteChatRetryWritesOpForAnOnlineHost(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	const itemID = "8888888888888888"
	writeLocalChats(t, f.clientSvc, []Chat{{
		ID: f.chatID, Title: "remote", HostID: f.hostID, Created: 1762764000,
	}})
	if _, err := f.clientSvc.AppendChatItem(f.chatID, ChatItem{
		DocID: itemID, Kind: ChatUser, Text: "帮我修登录",
	}); err != nil {
		t.Fatalf("AppendChatItem: %v", err)
	}
	if err := f.clientSvc.SetChatItemExec(f.chatID, itemID, "error", f.hostID, 1, "sidecar exited"); err != nil {
		t.Fatalf("SetChatItemExec: %v", err)
	}

	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		f.app.retryRemoteUserItem(c, ChatItem{
			ID: docRowPrefix + itemID, DocID: itemID, Kind: ChatUser,
			ExecState: "error", ExecAttempt: 1,
		})
		if c.meta.ID != f.chatID {
			t.Fatalf("retried chat = %q, want %q", c.meta.ID, f.chatID)
		}
	})

	state, exists, err := f.clientSvc.ChatItemExec(f.chatID, itemID)
	if err != nil || !exists || state != "queued" {
		t.Fatalf("exec after online retry = %q exists=%v err=%v, want queued", state, exists, err)
	}
	item := chatDocItemForTest(t, f.clientSvc, f.chatID, itemID)
	if item.Exec == nil || item.Exec.Attempt != 2 {
		t.Fatalf("exec = %+v, want attempt 2", item.Exec)
	}
}
