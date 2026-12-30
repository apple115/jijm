package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/host"
	"jijm/internal/i18n"
	"jijm/internal/remote"
)

type remoteChatRestartState uint8

const (
	remoteChatRestartOffline remoteChatRestartState = iota
	remoteChatRestartChecking
	remoteChatRestartUnsupported
	remoteChatRestartReady
)

type remoteChatRestartTarget struct {
	state  remoteChatRestartState
	link   *remoteChatLink
	client core.PairedClient
	caps   host.Caps
}

func (a *App) remoteChatRestartTarget(chat *chatState) remoteChatRestartTarget {
	link := a.remoteChatLinkForHost(chat.meta.HostID)
	if link == nil || link.ChatID() != chat.meta.ID {
		return remoteChatRestartTarget{state: remoteChatRestartOffline}
	}
	if link.State() == remoteChatConnecting {
		return remoteChatRestartTarget{state: remoteChatRestartChecking}
	}
	client := link.storedClient()
	if link.State() != remoteChatOnline || client == nil {
		return remoteChatRestartTarget{state: remoteChatRestartOffline}
	}
	select {
	case <-client.Done():
		return remoteChatRestartTarget{state: remoteChatRestartOffline}
	default:
	}
	hello, seen := client.Hello()
	if !seen {
		return remoteChatRestartTarget{state: remoteChatRestartChecking}
	}
	caps := host.Caps{Version: hello.HostAPI, Domains: hello.Domains, ChatRestart: hello.ChatRestart}
	if link.restartUnsupported || !caps.HasChatRestart() {
		return remoteChatRestartTarget{state: remoteChatRestartUnsupported}
	}
	return remoteChatRestartTarget{state: remoteChatRestartReady, link: link, client: client, caps: caps}
}

func (a *App) restartHostName(chat *chatState) string {
	name := a.hostDisplayName(chat.meta.HostID)
	if name == chat.meta.HostID {
		return remoteHostName(chat)
	}
	return name
}

func (state remoteChatRestartState) hint(name string) string {
	name = strings.TrimSpace(name)
	switch state {
	case remoteChatRestartOffline:
		if name == "" {
			return i18n.T("Host offline", "主机离线")
		}
		return "主机「" + name + "」未连接"
	case remoteChatRestartChecking:
		if name == "" {
			return i18n.T("Checking remote restart…", "正在确认是否支持远端重启…")
		}
		return "正在确认主机「" + name + "」是否支持远端重启…"
	case remoteChatRestartUnsupported:
		if name == "" {
			return i18n.T("Update jijm host to restart", "更新 jijm host 后即可远端重启")
		}
		return "更新主机「" + name + "」上的 jijm host 后即可远端重启"
	default:
		return ""
	}
}

func (a *App) restartRemoteChatOrchestrator(chat *chatState) {
	if chat == nil || a.runCtx == nil || a.stopping {
		return
	}
	target := a.remoteChatRestartTarget(chat)
	name := a.restartHostName(chat)
	if target.state != remoteChatRestartReady {
		a.notify("无法重启远端编排器："+target.state.hint(name), true)
		return
	}
	control := host.NewRemoteHost(chat.meta.HostID, target.client, target.caps).ChatControl()
	chatID := chat.meta.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := control.Restart(ctx, chatID)
		a.submit(func() {
			if err == nil {
				a.notify("已请求 host 重启编排器", false)
				return
			}
			reason := err.Error()
			if remoteChatMethodUnavailable(err) {
				if target.link.storedClient() == target.client {
					target.link.restartUnsupported = true
				}
				reason = remoteChatRestartUnsupported.hint(name)
			}
			a.notify("重启远端编排器失败："+reason, true)
		})
	}()
}

func remoteChatMethodUnavailable(err error) bool {
	if errors.Is(err, host.ErrOutdated) {
		return true
	}
	var protocol *remote.ProtocolError
	return errors.As(err, &protocol) && (protocol.Code == "unsupported" ||
		(protocol.Code == "bad_request" && protocol.Message == "unknown method"))
}
