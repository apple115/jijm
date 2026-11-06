package app

import (
	"context"
	"encoding/json"
	"errors"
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

func TestCapabilitiesArriveAndReplace(t *testing.T) {
	a := New("")
	c := a.active()
	a.onClaudeFor(c, claude.Message{Type: "commands", Commands: []claude.SlashCommand{{Name: "usage", Aliases: []string{"cost"}, Builtin: true}}})
	a.onClaudeFor(c, claude.Message{Type: "models", Models: []claude.ModelInfo{{Value: "sonnet", DisplayName: "Sonnet", ResolvedModel: "claude-sonnet"}}})
	if !c.commandsLoaded || !c.modelsLoaded || len(c.commands) != 1 || len(c.models) != 1 || c.commands[0].Aliases[0] != "cost" {
		t.Fatalf("capabilities not installed: %+v", c)
	}
	a.onClaudeFor(c, claude.Message{Type: "commands", Commands: []claude.SlashCommand{{Name: "review"}}})
	a.onClaudeFor(c, claude.Message{Type: "models"})
	if len(c.commands) != 1 || c.commands[0].Name != "review" || len(c.models) != 0 {
		t.Fatalf("capabilities were appended instead of replaced: %+v %+v", c.commands, c.models)
	}
}

func TestStaleCapabilityAndModelFramesIgnored(t *testing.T) {
	a := New("")
	c := a.active()
	c.generation = 2
	c.orchModel = "current"
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	s := &capabilitySession{messages: make(chan claude.Message, 3)}
	s.messages <- claude.Message{Type: "commands", Commands: []claude.SlashCommand{{Name: "old"}}}
	s.messages <- claude.Message{Type: "models", Models: []claude.ModelInfo{{Value: "old"}}}
	s.messages <- claude.Message{Type: "model", Model: "old"}
	close(s.messages)
	go a.readChatOrchestrator(c, s, 1)
	for range 4 {
		waitCallback(t, posted)
	}
	if c.commandsLoaded || c.modelsLoaded || c.orchModel != "current" || len(c.items) != 0 {
		t.Fatalf("stale frames changed chat: %+v", c)
	}
}

func TestChatModelOverrideUsedAtStart(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		return nil, errors.New("stub")
	}
	a := New("")
	a.runCtx = context.Background()
	a.cfg.Model = "global"
	c := a.active()
	c.meta.Model = "chat-model"
	c.commandsLoaded = true
	c.modelsLoaded = true
	c.commands = []claude.SlashCommand{{Name: "old"}}
	a.startChatOrchestrator(c)
	if opts := waitOptions(t, started); opts.Model != "chat-model" {
		t.Fatalf("start model %q", opts.Model)
	}
	if c.commandsLoaded || c.modelsLoaded || len(c.commands) != 0 {
		t.Fatal("new generation kept old capabilities")
	}
}

func TestSetChatModelLiveAndResetWithoutRestart(t *testing.T) {
	a := New("")
	a.cfg.Model = "global"
	c := a.active()
	s := &capabilitySession{models: make(chan string, 3)}
	c.orch = s
	c.generation = 3
	c.orchWorking = true
	a.setChatModel(c, "sonnet")
	a.setChatModel(c, "opus")
	// The default choice is the global preference, not the CLI's own
	// default, so an explicit reset and an untouched chat agree.
	seq := c.modelSeq + 1
	a.setChatModel(c, "")
	for _, want := range []string{"sonnet", "opus", "global"} {
		select {
		case got := <-s.models:
			if got != want {
				t.Fatalf("model %q want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("SetModel not called")
		}
	}
	// Nothing was acknowledged yet: the click must not claim success.
	if !c.modelPending || c.currentModel != "" || c.orchModel != "" || c.meta.Model != "" {
		t.Fatalf("model selection reported before acknowledgement: %+v", c)
	}
	a.onClaudeFor(c, claude.Message{Type: "model", RequestID: seq, Model: "global"})
	if c.modelPending || c.orchModel != "global" || c.currentModel != "global" || c.modelError != "" {
		t.Fatalf("matching acknowledgement not applied: %+v", c)
	}
	if c.orch != s || c.generation != 3 || !c.orchWorking || !a.chatsDirty {
		t.Fatalf("model selection restarted or lost state: %+v", c)
	}
}

func TestChatModelAcknowledgementCorrelationAndFailureRollback(t *testing.T) {
	a := New("")
	c := a.active()
	a.cfg.Model = "global"
	c.orch = &capabilitySession{models: make(chan string, 2)}
	c.generation = 2
	c.orchWorking = true
	c.orchModel, c.currentModel = "confirmed-wire", "confirmed-wire"

	a.setChatModel(c, "opus")
	seq := c.modelSeq
	a.onClaudeFor(c, claude.Message{Type: "model", RequestID: seq - 1, Model: "stale"})
	if c.orchModel != "confirmed-wire" || c.currentModel != "confirmed-wire" || !c.modelPending {
		t.Fatalf("stale acknowledgement won: %+v", c)
	}

	a.onClaudeFor(c, claude.Message{Type: "error", Scope: "set_model", RequestID: seq, Error: "model rejected"})
	if c.modelPending || c.modelError != "model rejected" {
		t.Fatalf("matching failure not recorded: %+v", c)
	}
	// The failed selection never becomes the confirmed model.
	if c.orchModel != "confirmed-wire" || c.currentModel != "confirmed-wire" || c.meta.Model != "opus" {
		t.Fatalf("failure changed the confirmed model: %+v", c)
	}
}

func TestDefaultChatModelResolvesToConfiguredWireModel(t *testing.T) {
	a := New("")
	a.cfg.Model = "sonnet"
	c := a.active()
	c.models = []claude.ModelInfo{{Value: "sonnet", DisplayName: "Sonnet", ResolvedModel: "claude-sonnet-wire"}}
	c.orch = &capabilitySession{models: make(chan string, 1)}
	c.generation = 2
	a.setChatModel(c, "")
	select {
	case got := <-c.orch.(*capabilitySession).models:
		if got != "claude-sonnet-wire" {
			t.Fatalf("default sent %q, want the explicit configured model", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("default choice never reached the sidecar")
	}
	if c.meta.Model != "" {
		t.Fatalf("default persisted as an override: %q", c.meta.Model)
	}
}

func TestSetChatModelWithoutSidecarPersistsForNextStart(t *testing.T) {
	a := New("")
	c := a.active()
	a.setChatModel(c, "opus")
	store := &chatDocStore{}
	if _, err := SaveChats(context.Background(), store, a.chatMetas(), 0, nil); err != nil {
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

func TestChatModelOverrideUnaffectedByGlobalSync(t *testing.T) {
	a := New("")
	a.runCtx = context.Background()
	a.cfg.Model = "global-new"
	c := a.active()
	c.meta.Model = "opus"
	c.orchModel = "opus"
	s := &capabilitySession{}
	c.orch = s
	a.syncChatModel(c)
	if c.orch != s || c.orchStarting {
		t.Fatal("global sync replaced chat override")
	}
}

func TestLocalCommandOutputIsOneAssistantRowPerMessage(t *testing.T) {
	a := New("")
	for range 2 {
		a.applySDK(json.RawMessage(`{"type":"system","subtype":"local_command_output","uuid":"usage-1","content":"Tokens: 42\nCost: $0.01"}`))
	}
	a.applySDK(json.RawMessage(`{"type":"system","subtype":"local_command_output","uuid":"usage-2","content":"Tokens: 42\nCost: $0.01"}`))
	if len(a.chat) != 2 || a.chat[0].Kind != ChatAssistant || a.chat[0].Text != "Tokens: 42\nCost: $0.01" {
		t.Fatalf("local output %+v", a.chat)
	}
}

func TestSDKInitAndModelAcknowledgementUpdateDisplayedModel(t *testing.T) {
	a := New("")
	c := a.active()
	a.applySDKFor(c, json.RawMessage(`{"type":"system","subtype":"init","model":"claude-sonnet-resolved"}`))
	if c.currentModel != "claude-sonnet-resolved" {
		t.Fatalf("init model %q", c.currentModel)
	}
	a.onClaudeFor(c, claude.Message{Type: "model", Model: "opus"})
	if c.currentModel != "opus" {
		t.Fatalf("ack model %q", c.currentModel)
	}
	a.onClaudeFor(c, claude.Message{Type: "model"})
	if c.currentModel != "" {
		t.Fatalf("reset model %q", c.currentModel)
	}
}

func TestScopedCapabilityErrorDoesNotEndTurn(t *testing.T) {
	a := New("")
	c := a.active()
	c.orchWorking = true
	a.onClaudeFor(c, claude.Message{Type: "error", Scope: "commands", Error: "commands unavailable"})
	a.onClaudeFor(c, claude.Message{Type: "error", Scope: "set_model", Error: "model unavailable"})
	if !c.commandsLoaded || !c.orchWorking || c.orchErr != "" || len(c.items) != 0 {
		t.Fatalf("scoped error changed session: %+v", c)
	}
}
