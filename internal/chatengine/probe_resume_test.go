package chatengine

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// TestProbeBogusResume runs the installed CLIs against a session id none of
// them has. Every engine must report it as ErrSessionNotFound, because the
// runtimes rely on that to clear the id and start over.
func TestProbeBogusResume(t *testing.T) {
	if os.Getenv("JIJM_RESUME_PROBE") != "1" {
		t.Skip("set JIJM_RESUME_PROBE=1 to run against installed CLIs")
	}
	cases := []struct {
		id     ID
		resume string
		engine func(path string) Engine
	}{
		{Codex, "11111111-2222-3333-4444-555555555555", func(p string) Engine { return CodexEngine{Path: p} }},
		{Codex, "bogus-resume-probe-zzz-123", func(p string) Engine { return CodexEngine{Path: p} }},
		{Pi, "bogus-resume-probe-zzz-123", func(p string) Engine { return PiEngine{Path: p} }},
		{Agy, "bogus-resume-probe-zzz-123", func(p string) Engine { return AgyEngine{Path: p} }},
	}
	for _, tc := range cases {
		t.Run(string(tc.id)+"/"+tc.resume, func(t *testing.T) {
			path, err := Find(tc.id)
			if err != nil {
				t.Skip(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			session, err := tc.engine(path).Open(ctx, OpenOptions{Cwd: t.TempDir(), Resume: tc.resume})
			if err == nil {
				session.Close()
				t.Fatalf("%s resumed a session it does not have", tc.id)
			}
			t.Logf("%s Open(bogus) err = %v", tc.id, err)
			if !errors.Is(err, ErrSessionNotFound) {
				t.Fatalf("%s error is not ErrSessionNotFound: %v", tc.id, err)
			}
		})
	}
}

// TestProbeLiveResumeKeepsTheConversation runs each installed CLI twice and
// checks the second run still knows the first one's marker. It is the guard
// against "resume" that silently starts a blank conversation.
func TestProbeLiveResumeKeepsTheConversation(t *testing.T) {
	if os.Getenv("JIJM_RESUME_LIVE") != "1" {
		t.Skip("set JIJM_RESUME_LIVE=1 to run against installed CLIs")
	}
	for _, tc := range []struct {
		id     ID
		engine func(path string) Engine
	}{
		{Codex, func(p string) Engine { return CodexEngine{Path: p} }},
		{Agy, func(p string) Engine { return AgyEngine{Path: p} }},
		{Pi, func(p string) Engine { return PiEngine{Path: p} }},
	} {
		t.Run(string(tc.id), func(t *testing.T) {
			path, err := Find(tc.id)
			if err != nil {
				t.Skip(err)
			}
			engine := tc.engine(path)
			cwd := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
			defer cancel()
			marker := "resume-marker-" + string(tc.id)
			first, err := engine.Open(ctx, OpenOptions{Cwd: cwd, PermissionMode: "bypassPermissions"})
			if err != nil {
				t.Fatal(err)
			}
			sessionID := awaitSessionID(t, first)
			if err := first.Send(ctx, TurnInput{ID: "one", Text: "Remember this word: " + marker + ". Reply with just: stored"}); err != nil {
				t.Fatal(err)
			}
			awaitTurnEnd(t, first)
			if err := first.Close(); err != nil {
				t.Fatal(err)
			}

			second, err := engine.Open(ctx, OpenOptions{Cwd: cwd, Resume: sessionID, PermissionMode: "bypassPermissions"})
			if err != nil {
				t.Fatalf("%s resume %s: %v", tc.id, sessionID, err)
			}
			defer second.Close()
			if ready := awaitSessionID(t, second); ready != sessionID {
				t.Fatalf("%s resumed as %q, want %q", tc.id, ready, sessionID)
			}
			if err := second.Send(ctx, TurnInput{ID: "two", Text: "What word did I ask you to remember? Reply with just that word."}); err != nil {
				t.Fatal(err)
			}
			reply := awaitTurnText(t, second)
			if !strings.Contains(reply, marker) {
				t.Fatalf("%s lost the conversation on resume: %q", tc.id, reply)
			}
		})
	}
}

func awaitSessionID(t *testing.T, session Session) string {
	t.Helper()
	for {
		select {
		case ev, ok := <-session.Events():
			if !ok {
				t.Fatal("the engine closed before it reported its session")
			}
			if ev.Kind == SessionReady {
				return ev.SessionID
			}
		case <-time.After(90 * time.Second):
			t.Fatal("the engine never reported its session")
		}
	}
}

func awaitTurnEnd(t *testing.T, session Session) {
	t.Helper()
	for {
		select {
		case ev, ok := <-session.Events():
			if !ok {
				t.Fatal("the engine closed mid-turn")
			}
			if ev.Kind == TurnEnd {
				if ev.Status != Completed {
					t.Fatalf("turn ended %v: %s", ev.Status, ev.Error)
				}
				return
			}
		case <-time.After(3 * time.Minute):
			t.Fatal("the turn never ended")
		}
	}
}

func awaitTurnText(t *testing.T, session Session) string {
	t.Helper()
	var text strings.Builder
	for {
		select {
		case ev, ok := <-session.Events():
			if !ok {
				t.Fatal("the engine closed mid-turn")
			}
			switch ev.Kind {
			case TextFinal, TextDelta:
				text.WriteString(ev.Text)
			case TurnEnd:
				if ev.Status != Completed {
					t.Fatalf("turn ended %v: %s", ev.Status, ev.Error)
				}
				return text.String()
			}
		case <-time.After(3 * time.Minute):
			t.Fatal("the turn never ended")
		}
	}
}
