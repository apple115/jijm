package app

import (
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/hostcore"
	"jijm/internal/i18n"
)

const chatRowRecentWindow = time.Hour

func chatRowSubtitle(chat *chatState, activity chatRowActivity, run Run, now time.Time) (label, text string) {
	if chat == nil {
		return "", ""
	}
	facts := chat.itemFacts()
	switch activity {
	case chatRowQuestion:
		if facts.hasPendingQuestion {
			text = activityPreviewText(questionSummary(facts.pendingQuestion.Questions))
		}
		return i18n.T("Needs your answer", "需要你回答"), text
	case chatRowApproval:
		if facts.hasPendingPermission {
			text = activityPreviewText(firstChatRowText(facts.pendingPermission.ToolDetail, facts.pendingPermission.ToolName))
		}
		return i18n.T("Waiting for approval", "等待批准"), text
	case chatRowBlocked:
		return i18n.T("Worker blocked", "worker 被阻塞"), activityPreviewText(runDetail(run))
	case chatRowError:
		return i18n.T("Last run failed", "上次执行出错"), activityPreviewText(facts.boardError)
	case chatRowWorking:
		if tool := runningToolText(chat); tool != "" {
			return i18n.T("Running", "运行中"), tool
		}
		return i18n.T("Running", "运行中"), latestAssistantRowText(chat)
	}
	at := sidebarChatActivity(chat)
	if at.IsZero() || now.Sub(at) >= chatRowRecentWindow {
		return "", ""
	}
	return "", latestAssistantRowText(chat)
}

func firstChatRowText(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func runningToolItem(chat *chatState) (ChatItem, bool) {
	if chat == nil {
		return ChatItem{}, false
	}
	for i := len(chat.items) - 1; i >= 0; i-- {
		item := chat.items[i]
		if item.Kind != ChatTool || item.Subagent || item.ToolDone {
			continue
		}
		return item, true
	}
	return ChatItem{}, false
}

func runningToolText(chat *chatState) string {
	if item, ok := runningToolItem(chat); ok {
		return activityPreviewText(firstChatRowText(item.ToolDetail, item.ToolName))
	}
	return ""
}

// chatRowToolIconKind is the tool layer, independent of the status layer:
// it says which tool the agent is currently waiting on. None means there is
// no current tool (the ring centre stays empty); Unknown is a tool we do
// not categorise (MCP, dynamic and extension tools).
type chatRowToolIconKind int

const (
	chatRowToolIconNone chatRowToolIconKind = iota
	chatRowToolIconUnknown
	chatRowToolIconPrompt
	chatRowToolIconCode
	chatRowToolIconPython
	chatRowToolIconGo
	chatRowToolIconRust
	chatRowToolIconSwift
	chatRowToolIconRead
	chatRowToolIconSearch
	chatRowToolIconEdit
	chatRowToolIconWeb
	chatRowToolIconBot
	chatRowToolIconPlan
	chatRowToolIconClock
	chatRowToolIconNode
	chatRowToolIconZig
	chatRowToolIconRuby
)

func runningChatToolIcon(chat *chatState) chatRowToolIconKind {
	item, ok := runningToolItem(chat)
	if !ok {
		return chatRowToolIconNone
	}
	return chatToolIconKind(item)
}

func chatToolIconKind(item ChatItem) chatRowToolIconKind {
	switch chatFileTool(item.ToolName) {
	case "read":
		return chatRowToolIconRead
	case "edit", "write", "patch":
		return chatRowToolIconEdit
	}
	if core.IsShellTool(item.ToolName) {
		return shellCommandToolIcon(chatToolCommand(item))
	}
	verb := chatToolVerbName(item)
	switch verb {
	case "bash", "run_command", "exec", "shell", "run", "codemode", "code_mode", "terminal", "execute_command", "command":
		return shellCommandToolIcon(chatToolCommand(item))
	case "grep", "glob", "find", "ls", "search", "search_files", "list", "list_files":
		return chatRowToolIconSearch
	case "task", "agent", "subagent", "invoke_subagent", "manage_subagents", "spawn_agent", "swarm":
		return chatRowToolIconBot
	case "todo_write", "update_plan", "task_create", "task_update", "task_list", "plan":
		return chatRowToolIconPlan
	case "cron_create", "cron_delete", "cron_list", "schedule_wakeup", "schedule", "monitor", "manage_task", "wait":
		return chatRowToolIconClock
	default:
		if strings.HasPrefix(verb, "web") || strings.HasPrefix(verb, "browser") {
			return chatRowToolIconWeb
		}
		return chatRowToolIconUnknown
	}
}

// shellCommandToolIcon classifies a shell invocation by its first program:
// a plain command, a known language runtime with a mascot glyph, or another
// interpreter/runner under the generic code glyph.
func shellCommandToolIcon(command string) chatRowToolIconKind {
	program := shellFirstProgram(command)
	if program == "" {
		return chatRowToolIconPrompt
	}
	lower := strings.ToLower(program)
	switch {
	case lower == "py" || lower == "pytest" || strings.HasPrefix(lower, "python") || strings.HasSuffix(lower, ".py"):
		return chatRowToolIconPython
	case lower == "go":
		return chatRowToolIconGo
	case lower == "cargo" || lower == "rustc":
		return chatRowToolIconRust
	case lower == "swift" || lower == "swiftc":
		return chatRowToolIconSwift
	case lower == "node" || lower == "npm" || lower == "pnpm" || lower == "yarn" || lower == "npx":
		return chatRowToolIconNode
	case lower == "zig":
		return chatRowToolIconZig
	case lower == "ruby":
		return chatRowToolIconRuby
	}
	switch lower {
	case "bun", "deno", "make", "just", "gradle", "mvn", "java", "php", "lua", "sh", "bash", "zsh", "fish":
		// sh/bash themselves are plain shell invocations, not programs to run.
		if lower == "sh" || lower == "bash" || lower == "zsh" || lower == "fish" {
			return chatRowToolIconPrompt
		}
		return chatRowToolIconCode
	}
	return chatRowToolIconPrompt
}

// shellFirstProgram returns the basename of the first program a command runs,
// skipping leading assignments, wrappers and `cd … &&` segments.
func shellFirstProgram(command string) string {
	for _, segment := range strings.FieldsFunc(command, func(r rune) bool { return r == ';' }) {
		for _, part := range strings.Split(segment, "&&") {
			fields := strings.Fields(part)
			for len(fields) > 0 {
				field := fields[0]
				fields = fields[1:]
				if strings.Contains(field, "=") && !strings.ContainsAny(field, `/\"'`) {
					continue // leading VAR=value assignment
				}
				switch field {
				case "cd", "pushd", "export", "source", ".":
					fields = nil // abandon this segment, look at the next one
					continue
				case "timeout", "time", "nice", "stdbuf", "command", "env":
					continue // wrapper: the program follows
				}
				program := field
				if i := strings.LastIndex(program, "/"); i >= 0 {
					program = program[i+1:]
				}
				return strings.Trim(program, "\"'")
			}
		}
	}
	return ""
}

func latestAssistantRowText(chat *chatState) string {
	lastUser := -1
	for i, item := range chat.items {
		if item.Kind == ChatUser {
			lastUser = i
		}
	}
	for i := len(chat.items) - 1; i > lastUser; i-- {
		item := chat.items[i]
		if item.Kind != ChatAssistant || item.Subagent || strings.TrimSpace(item.Text) == "" {
			continue
		}
		if text := activityPreviewText(hostcore.ChatPreview(chat.items[:i+1])); text != "" {
			return text
		}
		return activityPreviewText(item.Text)
	}
	return ""
}
