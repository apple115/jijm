package app

import (
	"context"
	"time"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
	"jijm/internal/host"
)

const remoteCommandsUnsupported = "host 版本不支持斜杠命令，请在 host 上升级"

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
	c.modelPending = false
	if c.orch == nil {
		return
	}
	s.app.syncChatModel(c)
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
	// Model, effort, permission and slash commands are Claude wire features.
	// agy bridges interactive tool permissions over ACP; other engines keep
	// the base text/stop/continue scope.
	if s.chat == nil {
		return chatSessionCaps{
			LiveModel:      true,
			LiveEffort:     true,
			LivePermission: true,
			Commands:       true,
		}
	}
	switch chatEngineID(s.chat.meta) {
	case chatengine.Claude:
		return chatSessionCaps{
			LiveModel:      true,
			LiveEffort:     true,
			LivePermission: true,
			Commands:       true,
		}
	case chatengine.Agy, chatengine.Codex, chatengine.Pi:
		return chatSessionCaps{
			LiveModel:      true,
			LiveEffort:     true,
			LivePermission: true,
		}
	}
	return chatSessionCaps{}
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
	return s.app.liveChatLink(s.chat)
}

// liveChatLink is the remote-session link check every control shares: a link
// that watches another chat, or is not online, cannot carry a live write.
func (a *App) liveChatLink(c *chatState) (*remoteChatLink, string) {
	if c == nil {
		return nil, "没有打开的聊天"
	}
	l := a.remoteChatLinkForHost(a.chatHostID(c))
	if l == nil || l.ChatID() != c.meta.ID || l.State() != remoteChatOnline {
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
	projectID, title := c.meta.ProjectID, c.meta.Title
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		settings, settledID, err := s.app.callChatSetting(ctx, l, "chat.set_model", chatID, projectID, title, value)
		chatID = settledID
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
	projectID, title := c.meta.ProjectID, c.meta.Title
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		settings, settledID, err := s.app.callChatSetting(ctx, l, "chat.set_effort", chatID, projectID, title, value)
		chatID = settledID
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

func (s remoteChatSession) Commands() ([]claude.SlashCommand, bool, string) {
	c := s.chat
	if c == nil {
		return nil, false, "没有打开的聊天"
	}
	st := s.app.chatCommands(c)
	if len(st.cache) == 0 && s.app.projection != nil {
		if cached := s.app.projection.CachedCommands(s.app.chatHostID(c), c.meta.ProjectID, string(chatEngineID(c.meta))); len(cached) > 0 {
			st.cache = filterSupportedSlashCommands(cached)
		}
	}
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
		st.err = why
		return st.cache, false, st.err
	}
	if l.HelloSeen() && l.Caps().Version < host.HostChatCommandsAPIVersion {
		st.err = remoteCommandsUnsupported
		return st.cache, false, st.err
	}
	if !st.lastRequest.IsZero() && time.Since(st.lastRequest) < remoteCommandsCooldown {
		return st.cache, false, ""
	}
	s.app.requestRemoteChatCommands(c, l, false)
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
