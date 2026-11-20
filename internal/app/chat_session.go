package app

import (
	"context"
	"time"

	"jijm/internal/claude"
	"jijm/internal/host"
	"jijm/internal/remote"
)

// remoteCommandsUnsupported is the one answer a remote chat gives when the
// paired host is too old to carry a command list. It names the fix instead of
// claiming the local orchestrator is missing, and the composer shows it once
// rather than calling the host on every keystroke.
const remoteCommandsUnsupported = "host 版本不支持斜杠命令，请在 host 上升级"

// remoteCommandsCooldown is how long a remote chat waits before asking the
// host again after an attempt that answered neither a list nor an error. The
// palette asks once per frame while it is open, so without a floor an
// unresponsive host would be asked every frame.
const remoteCommandsCooldown = 3 * time.Second

// chatSessionCaps says which live controls one chat can carry. It is
// advisory: a local sidecar starts lazily, so a capability can be true before
// the process exists.
type chatSessionCaps struct {
	LiveModel      bool
	LiveEffort     bool
	LivePermission bool
	Commands       bool
}

// chatSession is the app layer's one interface to a conversation, whether it
// runs in this process or on a paired host. The chat UI routes sends, stops,
// model, effort, permission-mode and slash-command operations through it, so
// it never branches on chatIsRemote.
type chatSession interface {
	// Send adds one person's message. A local session blocks a second turn
	// while sending, exactly as before. A remote session only appends the row
	// to the chat document: the host queues and executes it, so several may
	// wait there.
	Send(text string, images []ChatImage)
	Interrupt()
	SetModel(value string)
	SetEffort(value string)
	SetPermission(value string)
	// Commands reports the slash commands and whether they are loaded, with
	// the last load error. A local chat reads its sidecar; a remote chat asks
	// the paired host and caches the answer.
	Commands() ([]claude.SlashCommand, bool, string)
	Caps() chatSessionCaps
	// Online reports whether the executor can accept a live control, with a
	// readable reason when it cannot.
	Online() (bool, string)
}

// chatSessionFor picks the implementation for one chat. An empty host id is
// this device (a legacy local row); a different host id means the chat
// executes there.
func (a *App) chatSessionFor(c *chatState) chatSession {
	if a.chatIsRemote(c) {
		return remoteChatSession{app: a, chat: c}
	}
	return localChatSession{app: a, chat: c}
}

// localChatSession runs a chat in this process through its Claude sidecar.
type localChatSession struct {
	app  *App
	chat *chatState
}

func (s localChatSession) Send(text string, images []ChatImage) {
	s.app.sendTurnFor(s.chat, text, images, "")
}

func (s localChatSession) Interrupt() {
	s.app.interruptChatTurn(s.chat)
}

func (s localChatSession) SetModel(value string) {
	c := s.chat
	if c == nil {
		return
	}
	if c.orch == nil {
		c.modelPending = false
		return
	}
	wire := s.app.wireChatModel(c)
	if providerMismatch(c.orchModel, wire) {
		c.modelPending = false
		s.app.syncChatModel(c)
		return
	}
	session, gen := c.orch, c.generation
	c.modelSeq++
	seq := c.modelSeq
	c.modelPending = true
	previous := c.modelWriteDone
	done := make(chan struct{})
	c.modelWriteDone = done
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		err := session.SetModel(wire, seq)
		if err != nil {
			// No acknowledgement can arrive for a command that never reached
			// the sidecar. The confirmed model is unchanged.
			s.app.submit(func() {
				if c.generation != gen || c.modelSeq != seq {
					return
				}
				c.modelPending = false
				c.modelError = err.Error()
				s.app.notify("切换模型失败："+err.Error(), true)
				s.app.correctChatModel(c)
			})
		}
	}()
}

func (s localChatSession) SetEffort(value string) {
	c := s.chat
	if c == nil || c.orch == nil {
		return
	}
	s.app.writeChatEffort(c)
}

func (s localChatSession) SetPermission(value string) {
	c := s.chat
	if c == nil || c.orch == nil {
		return
	}
	s.app.writeChatPermissionMode(c)
}

func (s localChatSession) Commands() ([]claude.SlashCommand, bool, string) {
	return s.app.localComposerCommands(s.chat)
}

func (s localChatSession) Caps() chatSessionCaps {
	return chatSessionCaps{
		LiveModel:      true,
		LiveEffort:     true,
		LivePermission: true,
		Commands:       true,
	}
}

func (s localChatSession) Online() (bool, string) {
	c := s.chat
	if c == nil {
		return false, "没有打开的聊天"
	}
	if c.orch != nil {
		return true, ""
	}
	if c.orchStarting {
		return false, "编排器启动中"
	}
	if s.app.stopping {
		return false, "正在退出"
	}
	return false, "编排器未连接"
}

// remoteChatSession runs a chat on its paired host. The chat document is the
// queue for turns; live controls travel over the host's chat link.
type remoteChatSession struct {
	app  *App
	chat *chatState
}

// link returns the chat's live link only while it watches this exact chat
// and is online. The second result is the readable reason otherwise.
func (s remoteChatSession) link() (*remoteChatLink, string) {
	if s.chat == nil {
		return nil, "没有打开的聊天"
	}
	l := s.app.remoteChatLinkForHost(s.chat.meta.HostID)
	if l == nil || l.ChatID() != s.chat.meta.ID || l.State() != remoteChatOnline {
		return nil, "host 未连接"
	}
	return l, ""
}

func (s remoteChatSession) Send(text string, images []ChatImage) {
	s.app.sendRemoteTurn(s.chat, text, images)
}

func (s remoteChatSession) Interrupt() {
	s.app.interruptRemoteChatTurn(s.chat)
}

func (s remoteChatSession) SetModel(value string) {
	c := s.chat
	if c == nil {
		return
	}
	l, why := s.link()
	if l == nil {
		c.modelPending = false
		c.modelError = why + "，无法切换模型"
		s.app.mirrorActive(c)
		return
	}
	c.modelSeq++
	seq := c.modelSeq
	c.modelPending = true
	c.modelError = ""
	s.app.mirrorActive(c)
	// Chain writes in selection order so a slow request cannot let an older
	// choice reach the host last. The seq guard may still discard a response
	// when a newer click exists.
	previous := c.modelWriteDone
	done := make(chan struct{})
	c.modelWriteDone = done
	chatID, gen := c.meta.ID, c.generation
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		var settings remote.ChatSettings
		err := l.Call(ctx, "chat.set_model", map[string]any{
			"chat_id": chatID,
			"value":   value,
		}, &settings)
		s.app.submit(func() {
			if c.meta.ID != chatID || c.generation != gen || c.modelSeq != seq {
				return
			}
			if err != nil {
				c.modelPending = false
				c.modelError = err.Error()
				s.app.notify("切换模型失败："+err.Error(), true)
				s.app.mirrorActive(c)
				return
			}
			c.modelPending = settings.ModelPending
			c.modelError = settings.ModelError
			if settings.ModelError == "" && !settings.ModelPending {
				c.currentModel = settings.Model
			}
			s.app.mirrorActive(c)
		})
	}()
}

func (s remoteChatSession) SetEffort(value string) {
	c := s.chat
	if c == nil {
		return
	}
	l, why := s.link()
	if l == nil {
		c.effortPending = false
		c.effortError = why + "，无法设置推理强度"
		s.app.mirrorActive(c)
		return
	}
	c.effortSeq++
	seq := c.effortSeq
	c.effortPending = true
	c.effortError = ""
	s.app.mirrorActive(c)
	// Chain writes in selection order so a slow request cannot let an older
	// choice reach the host last. The seq guard may still discard a response
	// when a newer click exists.
	previous := c.effortWriteDone
	done := make(chan struct{})
	c.effortWriteDone = done
	chatID, gen := c.meta.ID, c.generation
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		var settings remote.ChatSettings
		err := l.Call(ctx, "chat.set_effort", map[string]any{
			"chat_id": chatID,
			"value":   value,
		}, &settings)
		s.app.submit(func() {
			if c.meta.ID != chatID || c.generation != gen || c.effortSeq != seq {
				return
			}
			if err != nil {
				c.effortPending = false
				c.effortError = err.Error()
				s.app.notify("设置推理强度失败："+err.Error(), true)
				s.app.mirrorActive(c)
				return
			}
			c.effortPending = settings.EffortPending
			c.effortError = settings.EffortError
			s.app.mirrorActive(c)
		})
	}()
}

func (s remoteChatSession) SetPermission(value string) {
	// The existing remote path already persists the choice before sending,
	// keeps pending until the host acknowledges the exact mode, and retries
	// when the link comes back.
	s.app.writeRemoteChatPermissionMode(s.chat, value)
}

// Commands is the remote chat's non-blocking command-discovery state machine.
// The slash palette calls it once per frame while it is open, so it only
// reads cached state and starts at most one host request per attempt:
//   - a loaded list with no error is returned as it is;
//   - an error (an old host's upgrade message included) is returned with the
//     cache and is never retried automatically;
//   - an attempt in flight reports its cache and no error;
//   - an offline link or an old host is reported without any RPC;
//   - otherwise one background chat.commands is started, after a cooldown.
func (s remoteChatSession) Commands() ([]claude.SlashCommand, bool, string) {
	c := s.chat
	if c == nil {
		return nil, false, "没有打开的聊天"
	}
	st := s.app.chatCommands(c)
	if c.commandsLoaded && st.err == "" {
		st.cache = c.commands
		return c.commands, true, ""
	}
	if st.err != "" {
		return st.cache, false, st.err
	}
	if st.inflight {
		return st.cache, false, ""
	}
	l, why := s.link()
	if l == nil {
		// Offline is an error the person can see, and a watch reset or a
		// reconnect clears it so the next ask tries again.
		st.err = why
		return st.cache, false, st.err
	}
	if l.HelloSeen() && l.Caps().Version < host.HostChatCommandsAPIVersion {
		st.err = remoteCommandsUnsupported
		return st.cache, false, st.err
	}
	if !st.started.IsZero() && time.Since(st.started) < remoteCommandsCooldown {
		return st.cache, false, ""
	}
	s.app.requestRemoteChatCommands(c, l)
	return st.cache, false, ""
}

func (s remoteChatSession) Caps() chatSessionCaps {
	return chatSessionCaps{
		LiveModel:      true,
		LiveEffort:     true,
		LivePermission: true,
		Commands:       true,
	}
}

func (s remoteChatSession) Online() (bool, string) {
	l, why := s.link()
	if l == nil {
		return false, why
	}
	return true, ""
}
