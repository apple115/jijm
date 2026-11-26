package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"jijm/internal/claude"
)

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

type questionAnswerCall struct {
	requestID int
	answers   map[string]string
}

type questionSession struct {
	fakeOrch
	answers chan questionAnswerCall
	err     error
}

func (s *questionSession) AnswerQuestion(requestID int, answers map[string]string) error {
	if s.answers != nil {
		copied := make(map[string]string, len(answers))
		for question, answer := range answers {
			copied[question] = answer
		}
		s.answers <- questionAnswerCall{requestID, copied}
	}
	return s.err
}

func waitQuestionAnswer(t *testing.T, calls <-chan questionAnswerCall) questionAnswerCall {
	t.Helper()
	select {
	case call := <-calls:
		return call
	case <-time.After(5 * time.Second):
		t.Fatal("question answer write missing")
		return questionAnswerCall{}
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

func TestPermissionModeLabelMapping(t *testing.T) {
	labels := permissionModeLabels()
	if len(labels) != 2 {
		t.Fatalf("labels %q for %q, want 2 choices (auto, bypassPermissions)", labels, permissionModeChoices)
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
	for _, label := range []string{"", "bypassPermissions", "仅 hc", "询问", "unknown"} {
		if value, ok := permissionModeValue(label); ok {
			t.Fatalf("unknown label %q resolved to %q", label, value)
		}
	}
}

func TestPermissionModeDefaultsAndLegacyFallback(t *testing.T) {
	if got := permissionModeForChat(Chat{}); got != "auto" {
		t.Fatalf("default mode = %q, want auto", got)
	}
	if got := permissionModeForChat(Chat{Mode: "dontAsk"}); got != "auto" {
		t.Fatalf("legacy dontAsk = %q, want auto", got)
	}
	if got := permissionModeForChat(Chat{Mode: "plan"}); got != "auto" {
		t.Fatalf("legacy plan = %q, want auto", got)
	}
	if got := permissionModeForChat(Chat{Mode: "bypassPermissions"}); got != "bypassPermissions" {
		t.Fatalf("bypassPermissions = %q", got)
	}
}

func TestPermissionModeChangeRestartsIdleClaudeModel(t *testing.T) {
	settingsFile(t)
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 2)
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		started <- opts
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	c := a.active()
	c.meta.SessionID = "sess-1"
	c.orch = &fakeOrch{}
	c.orchMode = "auto"

	a.setChatPermissionMode(c, "bypassPermissions")
	opts := waitOptions(t, started)
	if opts.PermissionMode != "bypassPermissions" || opts.Resume != "sess-1" {
		t.Fatalf("restarted opts = mode:%q resume:%q", opts.PermissionMode, opts.Resume)
	}
}
