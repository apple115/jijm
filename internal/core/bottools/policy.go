package bottools

import (
	"fmt"
	"strings"

	"jijm/internal/core"
)

func MaySend(scope Scope, chat core.Chat) error {
	role := core.ChatRoleOf(chat)
	if role != core.ChatRoleWork {
		return fmt.Errorf("%w: chat_send only appends to a work chat, not a %s chat", ErrPolicy, role)
	}
	if strings.TrimSpace(chat.ProjectID) != scope.ProjectID {
		return fmt.Errorf("%w: chat %q belongs to another project", ErrScope, chat.ID)
	}
	if owner := core.NormalizeChatRef(chat.BotID); owner != "" && owner != scope.BotID {
		return fmt.Errorf("%w: chat %q belongs to another bot", ErrPolicy, chat.ID)
	}
	return nil
}

func MayRename(scope Scope, chat core.Chat) error {
	if strings.TrimSpace(chat.ProjectID) != scope.ProjectID {
		return fmt.Errorf("%w: chat %q belongs to another project", ErrScope, chat.ID)
	}
	if core.ChatRoleOf(chat) == core.ChatRoleBot {
		return fmt.Errorf("%w: the bot chat's title belongs to the project", ErrPolicy)
	}
	return nil
}

type ArchiveState struct {
	Board       core.BoardChat
	HostRunning bool
	LiveRun     bool
}

func ArchiveActivity(state ArchiveState) string {
	switch {
	case state.Board.Running || state.HostRunning:
		return "the chat is running"
	case state.Board.Waiting:
		return "the chat is waiting for the person"
	case state.LiveRun:
		return "a worker run is live"
	default:
		return ""
	}
}

func PlanArchive(chat core.Chat, archived bool) (bool, error) {
	if archived {
		if chat.ArchivedAt > 0 {
			return false, nil
		}
		if core.ChatRoleOf(chat) == core.ChatRoleBot {
			return false, fmt.Errorf("%w: a bot chat cannot be archived", ErrPolicy)
		}
		return true, nil
	}
	if chat.ArchivedAt == 0 {
		return false, nil
	}
	return true, nil
}

func MayInterrupt(scope Scope, chat core.Chat, running bool) error {
	if core.ChatRoleOf(chat) != core.ChatRoleWork {
		return fmt.Errorf("%w: a %s chat can never be interrupted by the bot", ErrPolicy, core.ChatRoleOf(chat))
	}
	owner := core.NormalizeChatRef(chat.BotID)
	if owner == "" || owner != scope.BotID {
		return fmt.Errorf("%w: chat %q was not created by this bot", ErrPolicy, chat.ID)
	}
	if strings.TrimSpace(chat.ProjectID) != scope.ProjectID {
		return fmt.Errorf("%w: chat %q belongs to another project", ErrScope, chat.ID)
	}
	if !running {
		return fmt.Errorf("%w: chat %q is not running", ErrPolicy, chat.ID)
	}
	return nil
}

func MayWatch(scope Scope, chat core.Chat) error {
	if chat.ID == scope.BotChatID {
		return fmt.Errorf("%w: a bot chat cannot watch itself", ErrPolicy)
	}
	return nil
}
