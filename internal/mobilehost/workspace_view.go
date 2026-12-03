package mobilehost

import (
	"strings"

	"jijm/internal/core"
	"jijm/internal/remote"
)

type ChatListState struct {
	Meta            core.Chat
	Preview         string
	Items           []core.ChatItem
	Working         bool
	PendingApproval bool
	PendingQuestion bool
	Unread          bool
	ReplyAttention  *remote.ChatReplyAttention
}

func WorkspaceSnapshot(version uint64, projects []core.Project, runs []core.Run, chats []ChatListState) remote.Snapshot {
	snapshot := remote.Snapshot{
		Version:  version,
		Projects: make([]remote.ProjectSummary, 0, len(projects)),
		Runs:     make([]remote.RunSummary, 0, len(runs)),
		Chats:    make([]remote.ChatSummary, 0, len(chats)),
	}
	projectNames := make(map[string]string, len(projects))
	for _, project := range projects {
		if _, exists := projectNames[project.ID]; project.ID != "" && !exists {
			projectNames[project.ID] = project.Name
		}
		snapshot.Projects = append(snapshot.Projects, remote.ProjectSummary{
			ID: project.ID, Name: project.Name, Machine: project.Host(), Path: project.Path, HostID: project.HostID,
		})
	}
	runsByChat := make(map[string][]core.Run)
	for _, run := range runs {
		runsByChat[run.ChatID] = append(runsByChat[run.ChatID], run)
		snapshot.Runs = append(snapshot.Runs, remote.RunSummary{
			ID: run.ID, Terminal: run.Terminal, Kind: run.Kind, ProjectID: run.Project,
			ChatID: run.ChatID, Host: run.Host, Name: run.Name, Cwd: run.Cwd, State: run.State,
			Status: run.Status, StatusKind: run.StatusKind, StatusMsg: run.StatusMsg,
			Turn: int(run.Turn), CreatedMS: int64(run.CreatedMS), FinishedMS: int64(run.FinishedMS),
		})
	}
	for _, chat := range chats {
		meta := chat.Meta
		if meta.ArchivedAt > 0 {
			continue
		}
		updated := meta.Updated
		if updated == 0 {
			updated = meta.Created * 1000
		}
		runs := runsByChat[meta.ID]
		preview := chat.Preview
		if preview == "" {
			preview = ChatPreview(chat.Items)
		}
		var prompts []remote.ChatPrompt
		if chat.PendingApproval || chat.PendingQuestion {
			prompts = chatNotificationPrompts(chat.Items)
		}
		snapshot.Chats = append(snapshot.Chats, remote.ChatSummary{
			ID: meta.ID, Title: meta.Title, ProjectID: meta.ProjectID, ProjectName: projectNames[meta.ProjectID],
			UpdatedMS: updated, Preview: preview, Role: core.ChatRoleOf(meta), BotID: strings.TrimSpace(meta.BotID), HostID: meta.HostID,
			Status:        core.ChatActivity(meta.ID, runs, chat.Working, chat.PendingApproval),
			NeedsApproval: chat.PendingApproval, NeedsAnswer: chat.PendingQuestion, Unread: chat.Unread, RunIDs: chatRunIDs(runs),
			ReplyAttention: chat.ReplyAttention,
			Prompts:        prompts,
		})
	}
	return snapshot
}

func chatNotificationPrompts(items []core.ChatItem) []remote.ChatPrompt {
	var prompts []remote.ChatPrompt
	for _, item := range items {
		if item.Kind != core.ChatPermission || item.PermissionState != core.PermissionPending || item.DocID == "" {
			continue
		}
		prompts = append(prompts, remote.ChatPrompt{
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
	const maxRunes = 120
	for i := len(items) - 1; i >= 0; i-- {
		text := strings.TrimSpace(items[i].Text)
		if text == "" {
			continue
		}
		count := 0
		for offset := range text {
			if count == maxRunes {
				return text[:offset]
			}
			count++
		}
		return text
	}
	return ""
}
