package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"jijm/internal/claude"
)

// Existing session fakes also implement the model control command.
func (*fakeOrch) SetModel(string, int) error              { return nil }
func (*closeRecorder) SetModel(string, int) error         { return nil }
func (*failingSession) SetModel(string, int) error        { return nil }
func (*gatedOrch) SetModel(string, int) error             { return nil }
func (*countingOrch) SetModel(string, int) error          { return nil }
func (*closeRecorderSidecar) SetModel(string, int) error  { return nil }
func (*failingTurnSidecar) SetModel(string, int) error    { return nil }
func (*gatedTurnSidecar) SetModel(string, int) error      { return nil }
func (*gatedRecordingSidecar) SetModel(string, int) error { return nil }
func (*flushProbeSidecar) SetModel(string, int) error     { return nil }

type capabilitySession struct {
	fakeOrch
	messages chan claude.Message
	models   chan string
	modelErr error
}

func (s *capabilitySession) Events() <-chan claude.Message { return s.messages }
func (s *capabilitySession) SetModel(model string, requestID int) error {
	s.models <- model
	return s.modelErr
}

func waitCallback(t *testing.T, posted <-chan func()) {
	t.Helper()
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("sidecar callback did not arrive")
	}
}

func TestSetChatModelWithoutSidecarPersistsForNextStart(t *testing.T) {
	a := New("")
	c := a.active()
	a.setChatModel(c, "opus")
	store := &chatDocStore{}
	if _, err := SaveChats(context.Background(), store, a.ChatMetas(), 0, nil); err != nil {
		t.Fatal(err)
	}
	chats, _, err := LoadChats(context.Background(), store)
	if err != nil || len(chats) != 1 || chats[0].Model != "opus" {
		t.Fatalf("persisted %+v err %v", chats, err)
	}
	a.setChatModel(c, "")
	raw, err := json.Marshal(c.meta)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["model"]; ok {
		t.Fatalf("empty override persisted: %s", raw)
	}
}
