package app

import (
	"strings"
	"time"

	"jijm/internal/mobilehost"
	"jijm/internal/remote"
)

type chatAgentStatusState struct {
	tracker  mobilehost.AgentStatusTracker
	remote   *remote.ChatAgentStatus
	expanded bool
	tab      string // "loops" | "todos" | "subagents"
}

type chatAgentLoopView struct {
	ID          string
	Tool        string
	Expression  string
	Schedule    string
	Prompt      string
	Recurring   bool
	CreatedAtMs int64
}

type chatAgentTodoView struct {
	ID         string
	Content    string
	ActiveForm string
	Status     string
}

type chatAgentSubagentView struct {
	ID          string
	Role        string
	Prompt      string
	Tool        string
	Status      string
	Background  bool
	StartedAtMs int64
}

type chatAgentStatusView struct {
	ChatID    string
	Loops     []chatAgentLoopView
	Todos     []chatAgentTodoView
	Subagents []chatAgentSubagentView
}

type chatAgentStatusSnapshot struct {
	chatID   string
	engine   string
	expanded bool
	tab      string
	busy     bool
	status   chatAgentStatusView
}

func applyRemoteChatAgentStatus(l *remoteChatLink, st remote.ChatAgentStatus) {
	if l == nil || st.ChatID == "" || st.ChatID != l.chatID {
		return
	}
	c := l.app.chatByID(st.ChatID)
	if c == nil || !l.app.chatIsRemote(c) ||
		strings.TrimSpace(c.meta.HostID) != l.record.HostID {
		return
	}
	if prev := c.agentStatus.remote; prev != nil && st.Version > 0 && prev.Version > 0 && st.Version < prev.Version {
		return
	}
	if len(st.Loops) == 0 && len(st.Todos) == 0 && len(st.Subagents) == 0 {
		c.agentStatus.remote = nil
		c.agentStatus.expanded = false
	} else {
		copied := st
		c.agentStatus.remote = &copied
	}
	l.app.publishUI()
}

func (a *App) activeChatAgentStatus(c *chatState, now time.Time) remote.ChatAgentStatus {
	if c == nil {
		return remote.ChatAgentStatus{}
	}
	if a.chatIsRemote(c) {
		if c.agentStatus.remote == nil {
			return remote.ChatAgentStatus{ChatID: c.meta.ID}
		}
		raw := *c.agentStatus.remote
		nowMs := now.UnixMilli()
		loops := make([]remote.ChatLoop, 0, len(raw.Loops))
		for _, loop := range raw.Loops {
			if loop.ExpiresAtMs > 0 && nowMs > loop.ExpiresAtMs+30_000 {
				continue
			}
			loops = append(loops, loop)
		}
		raw.Loops = loops
		return raw
	}
	return c.agentStatus.tracker.Snapshot(c.meta.ID, now)
}

func (a *App) activeChatAgentStatusView(c *chatState, now time.Time) chatAgentStatusView {
	st := a.activeChatAgentStatus(c, now)
	view := chatAgentStatusView{
		ChatID: st.ChatID,
	}
	if len(st.Loops) > 0 {
		view.Loops = make([]chatAgentLoopView, len(st.Loops))
		for i, loop := range st.Loops {
			view.Loops[i] = chatAgentLoopView{
				ID:          loop.ID,
				Tool:        loop.Tool,
				Expression:  loop.Expression,
				Schedule:    loop.Schedule,
				Prompt:      loop.Prompt,
				Recurring:   loop.Recurring,
				CreatedAtMs: loop.CreatedAtMs,
			}
		}
	}
	if len(st.Todos) > 0 {
		view.Todos = make([]chatAgentTodoView, len(st.Todos))
		for i, todo := range st.Todos {
			view.Todos[i] = chatAgentTodoView{
				ID:         todo.ID,
				Content:    todo.Content,
				ActiveForm: todo.ActiveForm,
				Status:     todo.Status,
			}
		}
	}
	if len(st.Subagents) > 0 {
		view.Subagents = make([]chatAgentSubagentView, len(st.Subagents))
		for i, ag := range st.Subagents {
			view.Subagents[i] = chatAgentSubagentView{
				ID:          ag.ID,
				Role:        ag.Role,
				Prompt:      ag.Prompt,
				Tool:        ag.Tool,
				Status:      ag.Status,
				Background:  ag.Background,
				StartedAtMs: ag.StartedAtMs,
			}
		}
	}
	return view
}

func agentStatusIsEmpty(st remote.ChatAgentStatus) bool {
	return len(st.Loops) == 0 && len(st.Todos) == 0 && len(st.Subagents) == 0
}

func agentStatusViewIsEmpty(st chatAgentStatusView) bool {
	return len(st.Loops) == 0 && len(st.Todos) == 0 && len(st.Subagents) == 0
}

func agentCompletedTodos(todos []remote.ChatTodo) int {
	n := 0
	for _, t := range todos {
		if t.Status == "completed" {
			n++
		}
	}
	return n
}

func agentCompletedTodoViews(todos []chatAgentTodoView) int {
	n := 0
	for _, t := range todos {
		if t.Status == "completed" {
			n++
		}
	}
	return n
}

func agentRunningSubagents(subagents []remote.ChatSubagent) int {
	n := 0
	for _, ag := range subagents {
		if ag.Status == "running" {
			n++
		}
	}
	return n
}

func agentRunningSubagentViews(subagents []chatAgentSubagentView) int {
	n := 0
	for _, ag := range subagents {
		if ag.Status == "running" {
			n++
		}
	}
	return n
}

func (a *App) sendAgentStatusInstruction(chat *chatState, instruction string) {
	if chat == nil || strings.TrimSpace(instruction) == "" {
		return
	}
	if ready, note := a.composerSendReady(chat); !ready {
		a.notify(note, true)
		return
	}
	a.chatSessionFor(chat).Send(instruction, nil)
	a.publishUI()
}

func formatAgentEngineLabel(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "claude":
		return "Claude Code"
	case "agy":
		return "AGY"
	case "codex":
		return "Codex"
	case "pi":
		return "Pi"
	default:
		return id
	}
}
