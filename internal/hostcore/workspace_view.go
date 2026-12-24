package hostcore

import (
	"strings"

	"jijm/internal/core"
	"jijm/internal/model"
)

type ChatListState struct {
	Meta           core.Chat
	Preview        string
	AssistantTurns int
	LastExecError  string
	Items          []core.ChatItem
	Working        bool
	// ExecRunning is the durable running marker from the chat's items: the
	// executing host set it, so it holds even where this host has no live
	// session for the chat (remote-bound, or just after a restart).
	ExecRunning bool
	TurnRunning bool
	// Hibernated marks a chat with no engine process resident.
	Hibernated      bool
	PendingApproval bool
	PendingQuestion bool
	Unread          bool
	CompletedTurnID string
	ReplyAttention  *model.ChatReplyAttention
}

func WorkspaceSnapshot(version uint64, projects []core.Project, runs []core.Run, chats []ChatListState) model.RemoteSnapshot {
	snapshot := model.RemoteSnapshot{
		Version:  version,
		Projects: make([]model.ProjectSummary, 0, len(projects)),
		Runs:     make([]model.RunSummary, 0, len(runs)),
		Chats:    make([]model.RemoteChatSummary, 0, len(chats)),
	}
	projectNames := make(map[string]string, len(projects))
	for _, project := range projects {
		if _, exists := projectNames[project.ID]; project.ID != "" && !exists {
			projectNames[project.ID] = project.Name
		}
		bots := core.ProjectBots(project)
		summaryBots := make([]model.ProjectBotSummary, 0, len(bots))
		for _, bot := range bots {
			summaryBots = append(summaryBots, model.ProjectBotSummary{ID: bot.Key(), Name: bot.Name})
		}
		snapshot.Projects = append(snapshot.Projects, model.ProjectSummary{
			ID: project.ID, Name: project.Name, Machine: project.Host(), Path: project.Path, HostID: project.HostID,
			BotHome: project.BotHome, OwnerHomeID: project.OwnerHomeID, OwnerBotID: project.OwnerBotID,
			Bots: summaryBots,
		})
	}
	runsByChat := make(map[string][]core.Run)
	for _, run := range runs {
		runsByChat[run.ChatID] = append(runsByChat[run.ChatID], run)
		snapshot.Runs = append(snapshot.Runs, model.RunSummary{
			ID: run.ID, Terminal: run.Terminal, Kind: run.Kind, ProjectID: run.Project,
			ChatID: run.ChatID, Host: run.Host, Name: run.Name, Cwd: run.Cwd, State: run.State,
			Status: run.Status, StatusKind: run.StatusKind, StatusMsg: run.StatusMsg,
			Turn: int(run.Turn), CreatedMS: int64(run.CreatedMS), FinishedMS: int64(run.FinishedMS),
		})
	}
	for _, chat := range chats {
		meta := chat.Meta
		updated := meta.Updated
		if updated == 0 {
			updated = meta.Created * 1000
		}
		runs := runsByChat[meta.ID]
		preview := chat.Preview
		if preview == "" {
			preview = ChatPreview(chat.Items)
		}
		var prompts []model.ChatPrompt
		if chat.PendingApproval || chat.PendingQuestion {
			prompts = chatNotificationPrompts(chat.Items)
		}
		turnRunning := chat.TurnRunning
		archivedAt := meta.ArchivedAt
		snapshot.Chats = append(snapshot.Chats, model.RemoteChatSummary{
			ID: meta.ID, Title: meta.Title, ProjectID: meta.ProjectID, ProjectName: projectNames[meta.ProjectID],
			UpdatedMS: updated, Preview: preview, Role: core.ChatRoleOf(meta), BotID: strings.TrimSpace(meta.BotID), HostID: meta.HostID,
			ParentChat:    strings.TrimSpace(meta.ParentChat),
			Status:        core.ChatActivity(meta.ID, runs, chat.Working, chat.PendingApproval),
			TurnRunning:   &turnRunning,
			ArchivedAt:    &archivedAt,
			Hibernated:    chat.Hibernated,
			NeedsApproval: chat.PendingApproval, NeedsAnswer: chat.PendingQuestion, Unread: chat.Unread, RunIDs: chatRunIDs(runs),
			CompletedTurnID: chat.CompletedTurnID,
			ReplyAttention:  chat.ReplyAttention,
			Prompts:         prompts,
		})
	}
	return snapshot
}

func chatNotificationPrompts(items []core.ChatItem) []model.ChatPrompt {
	var prompts []model.ChatPrompt
	for _, item := range items {
		if item.Kind != core.ChatPermission || item.PermissionState != core.PermissionPending || item.DocID == "" {
			continue
		}
		prompts = append(prompts, model.ChatPrompt{
			ItemID: item.DocID, Tool: item.ToolName,
			Question: len(item.Questions) > 0 || strings.EqualFold(item.ToolName, "AskUserQuestion"),
		})
	}
	return prompts
}

func chatRunIDs(runs []core.Run) []string {
	ids := make([]string, 0, len(runs))
	seen := make(map[string]bool, len(runs))
	for _, run := range runs {
		if !seen[run.ID] {
			seen[run.ID] = true
			ids = append(ids, run.ID)
		}
	}
	return ids
}

func ChatPreview(items []core.ChatItem) string {
	return core.ChatPreview(items)
}
