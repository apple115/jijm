package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
	"jijm/internal/host"
	"jijm/internal/remote"
)

// TestChatSessionForPicksLocalAndRemote pins the one branch: a chat bound to
// this device gets the local session, a chat bound elsewhere the remote one.
func TestChatSessionForPicksLocalAndRemote(t *testing.T) {
	a := New("")
	local := a.active()
	if _, ok := a.chatSessionFor(local).(localChatSession); !ok {
		t.Fatalf("local chat session = %T, want localChatSession", a.chatSessionFor(local))
	}
	remoteChat := &chatState{meta: Chat{ID: "abcdef23", Title: "remote", HostID: "host-1"}}
	if _, ok := a.chatSessionFor(remoteChat).(remoteChatSession); !ok {
		t.Fatalf("remote chat session = %T, want remoteChatSession", a.chatSessionFor(remoteChat))
	}

	localCaps := a.chatSessionFor(local).Caps()
	if !localCaps.LiveModel || !localCaps.LiveEffort || !localCaps.LivePermission || !localCaps.Commands {
		t.Fatalf("local caps = %+v, want every live control", localCaps)
	}
	remoteCaps := a.chatSessionFor(remoteChat).Caps()
	if !remoteCaps.LiveModel || !remoteCaps.LiveEffort || !remoteCaps.LivePermission || !remoteCaps.Commands {
		t.Fatalf("remote caps = %+v, want every live control including commands", remoteCaps)
	}
}

// TestRemoteChatSessionModelAndEffortUseHostRPCs covers the remote half: the
// persisted choice goes to the host as chat.set_model / chat.set_effort, and
// the ChatSettings response updates the chat's pending, error and confirmed
// fields.
func TestRemoteChatSessionModelAndEffortUseHostRPCs(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.backend.setChatSettings(remote.ChatSettings{
		Model:         "opus",
		Effort:        "max",
		ModelPending:  false,
		EffortPending: false,
	})

	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		f.app.setChatModel(c, "opus")
		f.app.setChatEffort(c, "max")
	})

	waitFor(t, "the host to receive the model and effort choices", 10*time.Second, func() bool {
		return len(f.backend.modelCalls()) == 1 && len(f.backend.effortCalls()) == 1
	})
	if got := f.backend.modelCalls()[0]; got != "opus" {
		t.Fatalf("chat.set_model = %q, want opus", got)
	}
	if got := f.backend.effortCalls()[0]; got != "max" {
		t.Fatalf("chat.set_effort = %q, want max", got)
	}

	waitFor(t, "the response to settle the model and effort chips", 10*time.Second, func() bool {
		var modelPending, effortPending bool
		var currentModel, modelError, effortError string
		f.ui.do(t, func() {
			c := f.app.chatByID(f.chatID)
			modelPending, effortPending = c.modelPending, c.effortPending
			currentModel, modelError, effortError = c.currentModel, c.modelError, c.effortError
		})
		return !modelPending && !effortPending && currentModel == "opus" &&
			modelError == "" && effortError == ""
	})
}

// TestRemoteChatSessionOfflineModelAndEffortError covers a host with no live
// link: the chip change leaves a readable error instead of panicking or
// pretending it reached the host.
func TestRemoteChatSessionOfflineModelAndEffortError(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	// No syncRemoteChatLink: the chat has no live link at all.
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		f.app.setChatModel(c, "opus")
		f.app.setChatEffort(c, "high")
	})

	var modelError, effortError string
	var modelPending, effortPending bool
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		modelError, effortError = c.modelError, c.effortError
		modelPending, effortPending = c.modelPending, c.effortPending
	})
	if !strings.Contains(modelError, "host 未连接") {
		t.Fatalf("model error = %q, want an unconnected-host message", modelError)
	}
	if !strings.Contains(effortError, "host 未连接") {
		t.Fatalf("effort error = %q, want an unconnected-host message", effortError)
	}
	if modelPending || effortPending {
		t.Fatalf("offline choices still pending: model=%v effort=%v", modelPending, effortPending)
	}
	if calls := f.backend.modelCalls(); len(calls) != 0 {
		t.Fatalf("offline model change reached the host: %v", calls)
	}
	if calls := f.backend.effortCalls(); len(calls) != 0 {
		t.Fatalf("offline effort change reached the host: %v", calls)
	}
}

// TestRemoteChatSessionEngineUsesHostRPC covers the remote half of agent
// switching: the choice goes to the host as chat.set_engine, and the reply's
// settings projection is what settles the chip and names the engine.
func TestRemoteChatSessionEngineUsesHostRPC(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	var err error
	f.ui.do(t, func() {
		err = f.app.switchChatEngine(f.app.chatByID(f.chatID), chatengine.Codex, true)
	})
	if err != nil {
		t.Fatalf("switchChatEngine: %v", err)
	}

	waitFor(t, "the host to receive the engine choice", 10*time.Second, func() bool {
		calls := f.backend.engineCalls()
		return len(calls) == 1 && calls[0] == "codex"
	})
	waitFor(t, "the reply to settle the engine chip", 10*time.Second, func() bool {
		var pending bool
		var engine, engineErr string
		f.ui.do(t, func() {
			c := f.app.chatByID(f.chatID)
			pending, engine, engineErr = c.enginePending, c.meta.Engine, c.engineError
		})
		return !pending && engine == "codex" && engineErr == ""
	})
}

// TestRemoteChatEngineSwitchNeedsTheLiveLink covers a host with no live link:
// the switch is refused with a readable reason, and the host receives nothing.
func TestRemoteChatEngineSwitchNeedsTheLiveLink(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	// No syncRemoteChatLink: the chat has no live link at all.
	var err error
	f.ui.do(t, func() {
		err = f.app.switchChatEngine(f.app.chatByID(f.chatID), chatengine.Codex, true)
	})
	if err == nil || !strings.Contains(err.Error(), "host 未连接") {
		t.Fatalf("switch error = %v, want an unconnected-host message", err)
	}
	if calls := f.backend.engineCalls(); len(calls) != 0 {
		t.Fatalf("offline engine change reached the host: %v", calls)
	}
}

// TestRemoteChatEngineSwitchCreatesTheUnknownChat covers a chat that exists
// only in this window's projection: the host answers chat.set_engine with
// unknown_chat until the switch materializes the chat there, then the retried
// switch lands.
func TestRemoteChatEngineSwitchCreatesTheUnknownChat(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setUnknownChat(f.chatID, true)
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	f.ui.do(t, func() {
		if err := f.app.switchChatEngine(f.app.chatByID(f.chatID), chatengine.Codex, true); err != nil {
			t.Fatalf("switchChatEngine: %v", err)
		}
	})

	waitFor(t, "the host to create the chat", 10*time.Second, func() bool {
		created := f.backend.createdChatCalls()
		return len(created) == 1 && created[0].ChatID == f.chatID
	})
	waitFor(t, "the retried engine choice", 10*time.Second, func() bool {
		calls := f.backend.engineCalls()
		return len(calls) == 1 && calls[0] == "codex"
	})
	waitFor(t, "the reply to settle the engine chip", 10*time.Second, func() bool {
		var pending bool
		var engine, engineErr string
		f.ui.do(t, func() {
			c := f.app.chatByID(f.chatID)
			pending, engine, engineErr = c.enginePending, c.meta.Engine, c.engineError
		})
		return !pending && engine == "codex" && engineErr == ""
	})
}

// TestRemoteChatModelSwitchCreatesTheUnknownChat covers a model choice sent
// before the chat reached its host: the switch materializes the chat and
// retries instead of surfacing unknown_chat.
func TestRemoteChatModelSwitchCreatesTheUnknownChat(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setUnknownChat(f.chatID, true)
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.backend.setChatSettings(remote.ChatSettings{Model: "opus"})

	f.ui.do(t, func() { f.app.setChatModel(f.app.chatByID(f.chatID), "opus") })

	waitFor(t, "the host to create the chat", 10*time.Second, func() bool {
		created := f.backend.createdChatCalls()
		return len(created) == 1 && created[0].ChatID == f.chatID
	})
	waitFor(t, "the retried model choice", 10*time.Second, func() bool {
		calls := f.backend.modelCalls()
		return len(calls) == 1 && calls[0] == "opus"
	})
	waitFor(t, "the reply to settle the model chip", 10*time.Second, func() bool {
		var pending bool
		var model, modelErr string
		f.ui.do(t, func() {
			c := f.app.chatByID(f.chatID)
			pending, model, modelErr = c.modelPending, c.currentModel, c.modelError
		})
		return !pending && model == "opus" && modelErr == ""
	})
}

// TestRemoteChatEffortSwitchCreatesTheUnknownChat covers a reasoning-effort
// choice sent before the chat reached its host.
func TestRemoteChatEffortSwitchCreatesTheUnknownChat(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setUnknownChat(f.chatID, true)
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.backend.setChatSettings(remote.ChatSettings{Effort: "max"})

	f.ui.do(t, func() { f.app.setChatEffort(f.app.chatByID(f.chatID), "max") })

	waitFor(t, "the host to create the chat", 10*time.Second, func() bool {
		created := f.backend.createdChatCalls()
		return len(created) == 1 && created[0].ChatID == f.chatID
	})
	waitFor(t, "the retried effort choice", 10*time.Second, func() bool {
		calls := f.backend.effortCalls()
		return len(calls) == 1 && calls[0] == "max"
	})
	waitFor(t, "the reply to settle the effort chip", 10*time.Second, func() bool {
		var pending bool
		var effortErr string
		f.ui.do(t, func() {
			c := f.app.chatByID(f.chatID)
			pending, effortErr = c.effortPending, c.effortError
		})
		return !pending && effortErr == ""
	})
}

func TestRemoteChatSessionOldHostCommands(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	link := f.waitOnline()
	f.ui.do(t, func() {
		link.hostHello.Store(true)
		link.hostAPI.Store(int64(host.HostChatCommandsAPIVersion - 1))
	})

	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		session := f.app.chatSessionFor(c)
		if !session.Caps().Commands {
			t.Fatal("a remote session lost the commands capability")
		}
		commands, loaded, errText := session.Commands()
		if len(commands) != 0 || loaded || errText != remoteCommandsUnsupported {
			t.Fatalf("old host Commands = %v, %v, %q", commands, loaded, errText)
		}
		if got := f.app.composerCommands(c); len(got) != 0 {
			t.Fatalf("old host composer commands = %+v, want empty", got)
		}
		if _, _, again := session.Commands(); again != remoteCommandsUnsupported {
			t.Fatalf("repeated ask = %q, want %q", again, remoteCommandsUnsupported)
		}
		f.app.retryComposerCommands(c)
		if got := f.app.chatCommands(c).err; got != remoteCommandsUnsupported {
			t.Fatalf("remote retry error = %q, want %q", got, remoteCommandsUnsupported)
		}
	})
	if calls := f.backend.commandRefreshCalls(); len(calls) != 0 {
		t.Fatalf("an old host was asked for commands: %v", calls)
	}
}

func TestRemoteChatCommandsErrorMapsLegacyHosts(t *testing.T) {
	for _, err := range []error{
		&remote.ProtocolError{Code: "unsupported", Message: "chat.commands is unavailable"},
		&remote.ProtocolError{Code: "bad_request", Message: "unknown method"},
		&remote.ProtocolError{Code: "unknown_chat", Message: "unknown_chat"},
	} {
		want := remoteCommandsUnsupported
		if err.(*remote.ProtocolError).Code == "unknown_chat" {
			want = err.Error()
		}
		if got := remoteChatCommandsError(err); got != want {
			t.Fatalf("remoteChatCommandsError(%v) = %q, want %q", err, got, want)
		}
	}
}

// TestLocalChatSessionCommandsUnchanged keeps local discovery exactly as it
// was: loaded commands come back from the sidecar cache, and retry still uses
// the local refresh path.
func TestLocalChatSessionCommandsUnchanged(t *testing.T) {
	a := New("")
	c := a.active()
	c.commands = []claude.SlashCommand{{Name: "usage", Description: "show usage"}}
	c.commandsLoaded = true

	session := a.chatSessionFor(c)
	if !session.Caps().Commands {
		t.Fatal("the local session lost slash commands")
	}
	commands, loaded, errText := session.Commands()
	if !loaded || errText != "" || len(commands) != 1 || commands[0].Name != "usage" {
		t.Fatalf("local Commands = %+v, %v, %q", commands, loaded, errText)
	}
	if got := a.composerCommands(c); len(got) != 1 || got[0].Name != "usage" {
		t.Fatalf("local composer commands = %+v", got)
	}
	if got := a.chatCommands(c).err; got != "" {
		t.Fatalf("local command state has an error: %q", got)
	}
}

// TestRemoteChatSettingsEventSettlesModelAndEffort covers the pushed
// projection: chat.set_model/chat.set_effort usually answer "pending" while
// the host sidecar starts or works, and only the later chat.settings event
// carries the acknowledgement that clears the spinner.
func TestRemoteChatSettingsEventSettlesModelAndEffort(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	data, err := json.Marshal(map[string]any{
		"chat_id": f.chatID,
		"settings": remote.ChatSettings{
			Model:         "opus-wire",
			Effort:        "high",
			Mode:          "plan",
			ModelPending:  false,
			EffortPending: false,
			ModelError:    "",
			EffortError:   "",
			ModeError:     "",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var noLink bool
	var modelPending, effortPending, modePending bool
	var currentModel, modelError, effortError, modeAck string
	var modelTip string
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		c.modelPending, c.modelError, c.currentModel = true, "old model error", "stale-model"
		c.effortPending, c.effortError = true, "old effort error"
		c.modePending, c.modeTarget, c.modeAck = true, "plan", ""
		l := f.app.remoteChatLink()
		if l == nil {
			noLink = true
			return
		}
		l.handleEvent(l.gen, remote.Event{Name: "chat.settings", Data: data})
		modelPending, effortPending, modePending = c.modelPending, c.effortPending, c.modePending
		currentModel, modelError, effortError, modeAck = c.currentModel, c.modelError, c.effortError, c.modeAck
		_, modelTip = f.app.modelStatus(c)
	})
	if noLink {
		t.Fatal("the remote chat has no live link")
	}
	if modelPending || effortPending || modePending {
		t.Fatalf("after chat.settings pending = model:%v effort:%v mode:%v", modelPending, effortPending, modePending)
	}
	if currentModel != "opus-wire" || modelError != "" || effortError != "" {
		t.Fatalf("after chat.settings model=%q modelError=%q effortError=%q",
			currentModel, modelError, effortError)
	}
	if modeAck != "plan" {
		t.Fatalf("mode ack = %q, want plan", modeAck)
	}
	if strings.Contains(modelTip, "等待 SDK 确认") {
		t.Fatalf("composer model chip still reports pending: %q", modelTip)
	}
}

// TestRemoteChatSettingsEventIgnoresAnotherChat keeps a late event from the
// previous watch out of the active chat's state.
func TestRemoteChatSettingsEventIgnoresAnotherChat(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	data, err := json.Marshal(map[string]any{
		"chat_id": "abcdef24",
		"settings": remote.ChatSettings{
			Model:        "other-model",
			ModelPending: false,
			ModelError:   "",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var noLink bool
	var modelPending, effortPending bool
	var currentModel, modelError, effortError string
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		c.modelPending, c.modelError, c.currentModel = true, "keep model error", "keep-model"
		c.effortPending, c.effortError = true, "keep effort error"
		l := f.app.remoteChatLink()
		if l == nil {
			noLink = true
			return
		}
		l.handleEvent(l.gen, remote.Event{Name: "chat.settings", Data: data})
		modelPending, effortPending = c.modelPending, c.effortPending
		currentModel, modelError, effortError = c.currentModel, c.modelError, c.effortError
	})
	if noLink {
		t.Fatal("the remote chat has no live link")
	}
	if !modelPending || !effortPending || currentModel != "keep-model" ||
		modelError != "keep model error" || effortError != "keep effort error" {
		t.Fatalf("another chat's settings touched the watched chat: model=%v effort=%v current=%q modelError=%q effortError=%q",
			modelPending, effortPending, currentModel, modelError, effortError)
	}
}

// TestRemoteChatSettingsEventLoadsModels covers the palette's model source on
// a remote chat: no local sidecar ever runs there, so the pushed chat.settings
// is the only projection that can mark the list loaded and carry its choices.
func TestRemoteChatSettingsEventLoadsModels(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	data, err := json.Marshal(map[string]any{
		"chat_id": f.chatID,
		"settings": remote.ChatSettings{
			ModelsLoaded: true,
			Models: []remote.ChatSettingsChoice{
				{Name: "默认"},
				{Value: "sonnet", Name: "Sonnet 4.5"},
				{Value: "opus-wire", Name: "Opus 4.5"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var noLink bool
	var loaded bool
	var models []claude.ModelInfo
	var choices []claude.ModelInfo
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		c.models, c.modelsLoaded = nil, false
		l := f.app.remoteChatLink()
		if l == nil {
			noLink = true
			return
		}
		l.handleEvent(l.gen, remote.Event{Name: "chat.settings", Data: data})
		loaded = c.modelsLoaded
		models = append([]claude.ModelInfo(nil), c.models...)
		c.meta.Model = "opus-wire"
		choices = append([]claude.ModelInfo(nil), f.app.composerModels(c)...)
	})
	if noLink {
		t.Fatal("the remote chat has no live link")
	}
	if !loaded {
		t.Fatal("chat.settings did not mark the remote model list loaded")
	}
	want := []claude.ModelInfo{
		{Value: "sonnet", DisplayName: "Sonnet 4.5"},
		{Value: "opus-wire", DisplayName: "Opus 4.5"},
	}
	if len(models) != len(want) || models[0] != want[0] || models[1] != want[1] {
		t.Fatalf("remote models = %+v, want %+v", models, want)
	}
	if len(choices) != 3 || choices[0].DisplayName != "Default" || choices[1] != want[0] || choices[2] != want[1] {
		t.Fatalf("composer choices = %+v, want one default plus the host models", choices)
	}
}
