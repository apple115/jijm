package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"jijm/internal/claude"
	"jijm/internal/remote"
)

const chatActionMCP = "mcp-status"

const mcpReportTimeout = 8 * time.Second

const remoteMCPPendingRetry = 750 * time.Millisecond

var localChatCommands = []claude.SlashCommand{
	{Name: "mcp", Description: "显示当前聊天已连接的 MCP"},
}

func mergeLocalChatCommands(commands []claude.SlashCommand) []claude.SlashCommand {
	merged := make([]claude.SlashCommand, 0, len(commands)+len(localChatCommands))
	merged = append(merged, localChatCommands...)
	for _, command := range commands {
		name := strings.TrimPrefix(command.Name, "/")
		duplicate := false
		for _, known := range localChatCommands {
			if name == known.Name {
				duplicate = true
				break
			}
		}
		if !duplicate {
			merged = append(merged, command)
		}
	}
	return merged
}

func isMCPCommand(text string) bool {
	return strings.EqualFold(strings.TrimSpace(text), "/mcp")
}

func (a *App) submitComposer(text string) {
	chat := a.active()
	if chat == nil || !isMCPCommand(text) || len(a.draftImages) > 0 || len(chat.images) > 0 {
		a.send(text)
		return
	}
	a.clearDraft(chat)
	a.requestMCPReport(chat)
}

func (a *App) requestMCPReport(chat *chatState) {
	r := a.capabilityRuntimeFor(chat)
	r.reports++
	if a.chatIsRemote(chat) {
		a.requestRemoteMCPReport(chat)
		return
	}
	a.requestMCP(chat, "status", "")
	if r.reports > 0 && !r.pending && chat.orch != nil {
		a.flushMCPReport(chat, r.err)
		return
	}
	a.armMCPReportTimeout(chat, r)
}

func (a *App) armMCPReportTimeout(chat *chatState, r *capabilityRuntime) {
	chatID, gen := chat.meta.ID, chat.generation
	time.AfterFunc(mcpReportTimeout, func() {
		a.submit(func() {
			current := a.chatByID(chatID)
			if current == nil || current.generation != gen || a.capabilityRuntimeFor(current) != r || r.reports == 0 {
				return
			}
			note := "MCP 状态读取超时"
			if current.orchErr != "" {
				note = "MCP 状态读取失败：" + current.orchErr
			}
			a.flushMCPReport(current, note)
		})
	})
}

func (a *App) requestRemoteMCPReport(chat *chatState) {
	h, _, why := a.remoteCapabilityHost(chat)
	if h == nil {
		a.flushMCPReport(chat, why)
		return
	}
	if !h.Capabilities().CanManage() {
		a.flushMCPReport(chat, remoteCapabilitiesUnsupported)
		return
	}
	chatID, gen := chat.meta.ID, chat.generation
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteCapabilityTimeout)
		defer cancel()
		if err := h.Capabilities().MCP(ctx, chatID, "status", ""); err != nil {
			a.submit(func() { a.finishRemoteMCPReport(chatID, gen, nil, remoteCapabilityError(err)) })
			return
		}
		snapshot, err := h.Capabilities().Load(ctx, chatID)
		if err != nil {
			a.submit(func() { a.finishRemoteMCPReport(chatID, gen, nil, remoteCapabilityError(err)) })
			return
		}
		if snapshot.MCPPending {
			time.Sleep(remoteMCPPendingRetry)
			if next, nextErr := h.Capabilities().Load(ctx, chatID); nextErr == nil {
				snapshot = next
			}
		}
		a.submit(func() { a.finishRemoteMCPReport(chatID, gen, &snapshot, "") })
	}()
}

func (a *App) finishRemoteMCPReport(chatID string, gen int, snapshot *remote.CapabilitySnapshot, note string) {
	chat := a.chatByID(chatID)
	if chat == nil || chat.generation != gen || !a.chatIsRemote(chat) {
		return
	}
	r := a.capabilityRuntimeFor(chat)
	if snapshot != nil {
		applyRemoteMCPStatus(r, *snapshot)
	}
	if note == "" {
		note = r.err
	}
	if note == "" && r.pending {
		note = "MCP 状态刷新中"
	}
	a.flushMCPReport(chat, note)
}

func (a *App) flushMCPReport(chat *chatState, note string) {
	r := a.capabilityRuntimeFor(chat)
	if r.reports == 0 {
		return
	}
	r.reports = 0
	chat.seq++
	a.appendChatItem(chat, ChatItem{
		ID:     fmt.Sprintf("notice:%d", chat.seq),
		Kind:   ChatNotice,
		Text:   mcpReportText(r.servers, r.loaded, note),
		Action: chatActionMCP,
	})
}

func mcpReportText(servers []claude.MCPServerStatus, loaded bool, note string) string {
	lines := make([]string, 0, len(servers)+1)
	for _, server := range servers {
		lines = append(lines, mcpServerLine(server))
	}
	if len(lines) == 0 {
		switch {
		case note != "":
			return note
		case loaded:
			return "未连接任何 MCP"
		default:
			return "MCP 状态尚未就绪"
		}
	}
	if note != "" {
		lines = append(lines, note)
	}
	return strings.Join(lines, "\n")
}

func mcpServerLine(server claude.MCPServerStatus) string {
	name := strings.TrimSpace(server.Name)
	if name == "" {
		name = "未命名服务器"
	}
	status := strings.TrimSpace(server.Status)
	if status == "" {
		status = "unknown"
	}
	return name + "  " + status
}
