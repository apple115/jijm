package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"jijm/internal/claude"
)

// staleExecSession writes one chat row carrying a session id that was
// created on another machine, and returns that id. The host chat state and
// the workspace document both hold it, the way a migrated chat arrives.
func staleExecSession(t *testing.T, f *execFixtures, id string) string {
	t.Helper()
	writeLocalChats(t, f.svc, []Chat{{
		ID: f.chat.meta.ID, Title: f.chat.meta.Title, Created: f.chat.meta.Created,
		Updated: f.chat.meta.Updated, SessionID: id,
	}})
	f.ui.do(t, func() { f.chat.meta.SessionID = id })
	return id
}

// finishTurnWithError feeds the sidecar's turn_end for a failed document
// turn. A resume failure reaches the host as an error result; its subtype
// and error text travel on turn_end.
func (f *execFixtures) finishTurnWithError(t *testing.T, subtype string, errs ...string) {
	t.Helper()
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chat.meta.ID)
		if c == nil {
			return
		}
		f.app.onClaudeFor(c, claude.Message{
			Type: "turn_end", IsError: true, Subtype: subtype, Errors: errs,
		})
	})
}

// documentExecSessionID reports the session id the workspace document holds
// for the executor chat.
func documentExecSessionID(t *testing.T, f *execFixtures) string {
	t.Helper()
	meta, ok := f.svc.chatMeta(f.chat.meta.ID)
	if !ok {
		t.Fatal("the executor chat has no workspace row")
	}
	return meta.SessionID
}

// TestDocumentExecTurnRecoversFromAStaleSession covers the migration case:
// the chat's saved SDK session belongs to another machine, so the first
// document turn fails at the resume. The host must clear the id, requeue the
// same item once with attempt+1, and run it on a fresh sidecar instead of
// failing it or leaving it running.
func TestDocumentExecTurnRecoversFromAStaleSession(t *testing.T) {
	f := newExecFixtures(t)
	chatID := f.chat.meta.ID
	const itemID = "abcdef0123456789"
	staleID := staleExecSession(t, f, "sess-from-the-mac")

	retryOrch := &fakeOrch{turns: make(chan string, 2)}
	oldStart := startSidecar
	t.Cleanup(func() { startSidecar = oldStart })
	restarts := make(chan claude.Options, 1)
	release := make(chan struct{})
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		restarts <- opts
		<-release
		return retryOrch, nil
	}

	f.appendPhoneItem(t, itemID, "offline ping", nil)
	f.pushChatOps(t)
	expectTurn(t, f.orch, "offline ping")

	f.finishTurnWithError(t, "error_during_execution",
		"No conversation found with session ID: "+staleID)

	// The item is back in the document queue for a second attempt: neither
	// failed nor left running, and the executor slot is free.
	waitChatExecState(t, f.svc, chatID, itemID, "queued")
	if got := chatItemAttemptForTest(t, f.svc, chatID, itemID); got != 2 {
		t.Fatalf("requeued attempt = %d, want 2", got)
	}
	f.ui.do(t, func() {
		if f.app.chatExec.active[chatID] != nil {
			t.Errorf("the failed turn still owns the chat's executor slot")
		}
		if c := f.app.chatByID(chatID); c != nil && c.meta.SessionID != "" {
			t.Errorf("chat kept the stale session id %q", c.meta.SessionID)
		}
	})
	if got := documentExecSessionID(t, f); got != "" {
		t.Fatalf("workspace session id = %q, want cleared", got)
	}

	// The replacement sidecar starts without the stale id, and the normal
	// pump runs the same item once more.
	opts := waitOptions(t, restarts)
	if opts.Resume != "" {
		t.Fatalf("retry sidecar resumed %q, want a fresh session", opts.Resume)
	}
	close(release)
	expectTurn(t, retryOrch, "offline ping")
	waitChatExecState(t, f.svc, chatID, itemID, "running")

	f.finishTurn(t, false)
	waitChatExecState(t, f.svc, chatID, itemID, "done")
	if got := chatItemAttemptForTest(t, f.svc, chatID, itemID); got != 2 {
		t.Fatalf("done attempt = %d, want 2", got)
	}
	expectNoTurn(t, retryOrch)
}

// TestDocumentExecTurnSettlesErrorWhenTheRetryCannotResume bounds the
// automatic retry: only the first attempt is requeued. The fresh sidecar
// reports its own session id, that id fails to resume, and the item settles
// as an error the phone can retry by hand.
func TestDocumentExecTurnSettlesErrorWhenTheRetryCannotResume(t *testing.T) {
	f := newExecFixtures(t)
	chatID := f.chat.meta.ID
	const itemID = "fedcba9876543210"
	staleID := staleExecSession(t, f, "sess-from-the-mac")

	retryOrch := &fakeOrch{turns: make(chan string, 2)}
	oldStart := startSidecar
	t.Cleanup(func() { startSidecar = oldStart })
	starts := make(chan claude.Options, 4)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		starts <- opts
		return retryOrch, nil
	}

	f.appendPhoneItem(t, itemID, "offline ping", nil)
	f.pushChatOps(t)
	expectTurn(t, f.orch, "offline ping")
	f.finishTurnWithError(t, "error_during_execution",
		"No conversation found with session ID: "+staleID)

	if opts := waitOptions(t, starts); opts.Resume != "" {
		t.Fatalf("retry sidecar resumed %q, want a fresh session", opts.Resume)
	}
	expectTurn(t, retryOrch, "offline ping")
	waitChatExecState(t, f.svc, chatID, itemID, "running")

	// The fresh sidecar's own session cannot be resumed either. A second
	// automatic retry would loop, so the item settles.
	f.ui.do(t, func() {
		c := f.app.chatByID(chatID)
		if c == nil {
			return
		}
		f.app.onClaudeFor(c, claude.Message{Type: "ready", SessionID: "sess-fresh"})
		f.app.onClaudeFor(c, claude.Message{
			Type: "turn_end", IsError: true, Subtype: "error_during_execution",
			Errors: []string{"No conversation found with session ID: sess-fresh"},
		})
	})

	waitChatExecState(t, f.svc, chatID, itemID, "error")
	if got := chatItemAttemptForTest(t, f.svc, chatID, itemID); got != 2 {
		t.Fatalf("error attempt = %d, want 2", got)
	}
	f.ui.do(t, func() {
		if f.app.chatExec.active[chatID] != nil {
			t.Errorf("the failed retry still owns the chat's executor slot")
		}
		if c := f.app.chatByID(chatID); c != nil && c.meta.SessionID != "sess-fresh" {
			t.Errorf("second failure session id = %q, want untouched", c.meta.SessionID)
		}
	})
	select {
	case opts := <-starts:
		t.Fatalf("a second resume failure started another sidecar (resume=%q)", opts.Resume)
	case <-time.After(150 * time.Millisecond):
	}
}

// TestDocumentExecStartResumeFailureRecoversOnce covers the same stale
// session surfacing while the sidecar starts: the turn never reaches a
// sidecar, so the start failure must clear the id and requeue the item once
// instead of failing it (there is no person to offer "开始新会话" to).
func TestDocumentExecStartResumeFailureRecoversOnce(t *testing.T) {
	f := newExecFixtures(t)
	chatID := f.chat.meta.ID
	const itemID = "3c3c3c3c3c3c3c3c"
	staleID := staleExecSession(t, f, "sess-from-the-mac")
	// No sidecar is attached: the claim starts one and hits the stale id.
	f.ui.do(t, func() { f.chat.orch = nil })

	retryOrch := &fakeOrch{turns: make(chan string, 2)}
	oldStart := startSidecar
	t.Cleanup(func() { startSidecar = oldStart })
	starts := make(chan claude.Options, 4)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		starts <- opts
		if opts.Resume != "" {
			return nil, errors.New("No conversation found with session ID: " + opts.Resume)
		}
		return retryOrch, nil
	}

	f.appendPhoneItem(t, itemID, "offline ping", nil)
	f.pushChatOps(t)

	first := waitOptions(t, starts)
	if first.Resume != staleID {
		t.Fatalf("first start resumed %q, want %q", first.Resume, staleID)
	}
	second := waitOptions(t, starts)
	if second.Resume != "" {
		t.Fatalf("retry start resumed %q, want a fresh session", second.Resume)
	}
	expectTurn(t, retryOrch, "offline ping")
	waitChatExecState(t, f.svc, chatID, itemID, "running")
	if got := chatItemAttemptForTest(t, f.svc, chatID, itemID); got != 2 {
		t.Fatalf("retry attempt = %d, want 2", got)
	}
	if got := documentExecSessionID(t, f); got != "" {
		t.Fatalf("workspace session id = %q, want cleared", got)
	}

	f.finishTurn(t, false)
	waitChatExecState(t, f.svc, chatID, itemID, "done")
	expectNoTurn(t, retryOrch)
}

// TestDocumentExecSidecarCloseSettlesAClaimedTurn covers the gap that left
// items running forever: the sidecar's SDK session ends (the process can
// linger on stdin, so the Events channel never closes), and a claimed item
// must settle as an error the phone can retry.
func TestDocumentExecSidecarCloseSettlesAClaimedTurn(t *testing.T) {
	t.Run("before acceptance", func(t *testing.T) {
		f := newExecFixtures(t)
		chatID := f.chat.meta.ID
		const itemID = "0f0f0f0f0f0f0f0f"
		sidecar := &gatedTurnSidecar{entered: make(chan struct{}), release: make(chan struct{})}
		f.ui.do(t, func() { f.chat.orch = sidecar })

		f.appendPhoneItem(t, itemID, "close me", nil)
		f.pushChatOps(t)
		select {
		case <-sidecar.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("the turn never reached the sidecar")
		}

		f.ui.do(t, func() {
			c := f.app.chatByID(chatID)
			if c == nil {
				return
			}
			f.app.onClaudeFor(c, claude.Message{Type: "closed"})
		})
		waitChatExecState(t, f.svc, chatID, itemID, "error")
		f.ui.do(t, func() {
			if f.app.chatExec.active[chatID] != nil {
				t.Errorf("a closed sidecar left its claim running")
			}
		})
		close(sidecar.release)
	})

	t.Run("after acceptance", func(t *testing.T) {
		f := newExecFixtures(t)
		chatID := f.chat.meta.ID
		const itemID = "1e1e1e1e1e1e1e1e"
		f.appendPhoneItem(t, itemID, "close me too", nil)
		f.pushChatOps(t)
		expectTurn(t, f.orch, "close me too")

		f.ui.do(t, func() {
			c := f.app.chatByID(chatID)
			if c == nil {
				return
			}
			f.app.onClaudeFor(c, claude.Message{Type: "closed"})
		})
		// The turn was delivered but never finished: it is an error the
		// phone can retry, not a completed item and not a stuck one.
		waitChatExecState(t, f.svc, chatID, itemID, "error")
		f.ui.do(t, func() {
			if f.app.chatExec.active[chatID] != nil {
				t.Errorf("a closed sidecar left its claim running")
			}
		})
	})
}

// TestDocumentExecTurnDoesNotAutoRetryOtherErrors pins the other half of the
// bound: an ordinary turn failure settles the item on its first attempt.
func TestDocumentExecTurnDoesNotAutoRetryOtherErrors(t *testing.T) {
	f := newExecFixtures(t)
	chatID := f.chat.meta.ID
	const itemID = "2d2d2d2d2d2d2d2d"

	f.appendPhoneItem(t, itemID, "plain failure", nil)
	f.pushChatOps(t)
	expectTurn(t, f.orch, "plain failure")
	f.finishTurn(t, true)

	waitChatExecState(t, f.svc, chatID, itemID, "error")
	if got := chatItemAttemptForTest(t, f.svc, chatID, itemID); got != 1 {
		t.Fatalf("attempt = %d, want 1", got)
	}
	expectNoTurn(t, f.orch)
}
