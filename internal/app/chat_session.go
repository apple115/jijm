package app

import (
	"context"
	"time"

	"jijm/internal/claude"
	"jijm/internal/host"
)

const remoteCommandsUnsupported = "host 版本不支持斜杠命令，请在 host 上升级"

const remoteCommandsCooldown = 3 * time.Second

type chatSessionCaps struct {
	LiveModel      bool
	LiveEffort     bool
	LivePermission bool
	Commands       bool
}

func (a *App) chatSessionFor(c *chatState) remoteChatSession {
	return remoteChatSession{app: a, chat: c}
}

type remoteChatSession struct {
	app  *App
	chat *chatState
}

func (s remoteChatSession) link() (*remoteChatLink, string) {
	return s.app.liveChatLink(s.chat)
}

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

func (s remoteChatSession) Send(text string, images []ChatImage, attachments []ChatAttachment) {
	s.app.sendRemoteTurn(s.chat, text, images, attachments)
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

	previous := c.modelWriteDone
	done := make(chan struct{})
	c.modelWriteDone = done
	chatID, gen := c.meta.ID, c.generation
	projectID, title := c.meta.ProjectID, c.meta.Title
	createSettings := newChatSettings(c.meta)
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		settings, settledID, err := s.app.callChatSetting(ctx, l, "chat.set_model", chatID, projectID, title, value, createSettings)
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
			applySettingsModel(c, settings)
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

	previous := c.effortWriteDone
	done := make(chan struct{})
	c.effortWriteDone = done
	chatID, gen := c.meta.ID, c.generation
	projectID, title := c.meta.ProjectID, c.meta.Title
	createSettings := newChatSettings(c.meta)
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		settings, settledID, err := s.app.callChatSetting(ctx, l, "chat.set_effort", chatID, projectID, title, value, createSettings)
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

	s.app.writeRemoteChatPermissionMode(s.chat, value)
}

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
