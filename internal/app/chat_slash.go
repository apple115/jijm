package app

import (
	"fmt"
	"strings"
	"unicode"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
)

// parseSlashCommand extracts a leading "/command" token and its remaining text.
// Paths like "/Users/foo/bar" contain a second slash in the first token and
// are not treated as slash commands.
func parseSlashCommand(raw string) (name, args string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "/") {
		return "", "", false
	}
	body := trimmed[1:]
	if body == "" {
		return "", "", false
	}
	split := strings.IndexFunc(body, unicode.IsSpace)
	if split < 0 {
		name = body
	} else {
		name = body[:split]
		args = strings.TrimSpace(body[split:])
	}
	if name == "" || strings.Contains(name, "/") {
		return "", "", false
	}
	return strings.ToLower(name), args, true
}

func filterSupportedSlashCommands(cmds []claude.SlashCommand) []claude.SlashCommand {
	if len(cmds) == 0 {
		return nil
	}
	out := make([]claude.SlashCommand, 0, len(cmds))
	for _, cmd := range cmds {
		if strings.TrimSpace(cmd.Name) == "" || claude.IsUnsupportedStreamSlashCommand(cmd.Name) {
			continue
		}
		out = append(out, cmd)
	}
	return out
}

// withBuiltinSlashCommands ensures jijm's built-in commands (/btw, /context,
// /usage) are advertised without duplicating entries from the sidecar.
func withBuiltinSlashCommands(cmds []claude.SlashCommand) []claude.SlashCommand {
	has := make(map[string]bool, len(cmds))
	for _, cmd := range cmds {
		has[strings.ToLower(strings.TrimPrefix(strings.TrimSpace(cmd.Name), "/"))] = true
	}
	builtins := []claude.SlashCommand{
		{
			Name:         btwBuiltinName,
			Description:  btwBuiltinDesc,
			ArgumentHint: "<问题>",
			Builtin:      true,
		},
		{
			Name:        "context",
			Description: "查看当前会话的上下文占用",
			Builtin:     true,
		},
		{
			Name:        "usage",
			Description: "查看当前会话的 Token 与费用统计",
			Aliases:     []string{"cost"},
			Builtin:     true,
		},
	}
	out := make([]claude.SlashCommand, 0, len(cmds)+len(builtins))
	for _, b := range builtins {
		if !has[b.Name] {
			out = append(out, b)
		}
	}
	out = append(out, cmds...)
	return out
}

func (a *App) handleLocalSlashCommand(c *chatState, text string) bool {
	if a == nil || c == nil {
		return false
	}
	name, args, ok := parseSlashCommand(text)
	if !ok {
		return false
	}
	if claude.IsUnsupportedStreamSlashCommand(name) {
		a.appendLocalSlashReply(c, text, unsupportedSlashReply(name))
		return true
	}
	claudeLive := chatEngineID(c.meta) == chatengine.Claude && !a.chatIsRemote(c) && c.orch != nil
	switch name {
	case "context":
		if args != "" || claudeLive {
			return false
		}
		a.appendLocalSlashReply(c, text, a.formatLocalContextReply(c))
		return true
	case "usage", "cost":
		if args != "" || claudeLive {
			return false
		}
		a.appendLocalSlashReply(c, text, a.formatLocalUsageReply(c))
		return true
	}
	return false
}

func unsupportedSlashReply(name string) string {
	switch name {
	case "resume":
		return "命令 /resume 仅支持在终端 TUI 中使用，请在左侧会话列表直接切换或恢复会话。"
	case "clear":
		return "命令 /clear 在当前对话模式下无输出，请点击新建会话开始新对话。"
	default:
		return fmt.Sprintf("命令 /%s 仅支持在终端 TUI 中使用，当前聊天环境不可用。", name)
	}
}

func (a *App) formatLocalContextReply(c *chatState) string {
	c.contextUsage.load(c.meta.ID)
	n := len(c.contextUsage.snapshots)
	if n == 0 {
		engine := chatEngineID(c.meta)
		if engine != chatengine.Claude {
			return fmt.Sprintf("当前引擎（%s）暂未上报上下文用量快照。", engine.ErrorLabel())
		}
		return "当前会话暂无上下文用量快照（请先完成一轮对话后再查看）。"
	}
	snap := c.contextUsage.snapshots[n-1]
	pct := 0.0
	if snap.MaxTokens > 0 {
		pct = float64(snap.UsedTokens) * 100 / float64(snap.MaxTokens)
	}
	var b strings.Builder
	b.WriteString("## Context Usage\n\n")
	if model := strings.TrimSpace(a.composerModelName(c)); model != "" {
		fmt.Fprintf(&b, "**Model:** %s  \n", model)
	}
	fmt.Fprintf(&b, "**Tokens:** %s / %s (%.1f%%)", formatTokenCount(snap.UsedTokens), formatTokenCount(snap.MaxTokens), pct)
	if len(snap.Categories) > 0 {
		b.WriteString("\n\n| Category | Tokens |\n|----------|--------|\n")
		for _, cat := range snap.Categories {
			fmt.Fprintf(&b, "| %s | %s |\n", cat.Name, formatTokenCount(cat.Tokens))
		}
	}
	return strings.TrimSpace(b.String())
}

func (a *App) formatLocalUsageReply(c *chatState) string {
	u := c.usageSummary
	if u.Turns == 0 && u.InputTokens == 0 && u.OutputTokens == 0 && u.TotalCostUSD == 0 {
		engine := chatEngineID(c.meta)
		if engine != chatengine.Claude {
			return fmt.Sprintf("当前引擎（%s）暂未上报会话 Token 与费用统计。", engine.ErrorLabel())
		}
		return "当前会话暂无用量统计（完成一轮对话后可用）。"
	}
	return fmt.Sprintf(
		"## Session Usage\n\n- **Turns:** %d\n- **Estimated cost:** $%.4f\n- **Usage:** %s input, %s output, %s cache read, %s cache write",
		u.Turns,
		u.TotalCostUSD,
		formatTokenCount(u.InputTokens),
		formatTokenCount(u.OutputTokens),
		formatTokenCount(u.CacheReadTokens),
		formatTokenCount(u.CacheCreationTokens),
	)
}

func formatTokenCount(n int) string {
	if n >= 1000000 {
		return fmt.Sprintf("%.1fm", float64(n)/1000000)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%d", n)
}

func (a *App) appendLocalSlashReply(c *chatState, commandText, reply string) {
	c.seq++
	userID := fmt.Sprintf("slash-u:%d", c.seq)
	a.appendChatItem(c, ChatItem{
		ID:   userID,
		Kind: ChatUser,
		Text: strings.TrimSpace(commandText),
	})
	c.seq++
	a.appendChatItem(c, ChatItem{
		ID:   fmt.Sprintf("slash-a:%d", c.seq),
		Kind: ChatAssistant,
		Text: strings.TrimSpace(reply),
	})
	a.mirrorActive(c)
}
