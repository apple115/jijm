package bottools

import (
	"fmt"
	"strings"

	"jijm/internal/core"
)

// MaySend is the chat_send policy: an existing work chat in this project,
// never the bot's own chat and never another bot's work chat. It says nothing
// about permissions: chat_send appends text and never calls an approval or a
// permission-mode path.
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

// MayRename is the chat_rename policy: any chat in this project except the
// bot's own conversation, whose title names the project's bot. Only the title
// changes; content and ownership are never touched.
func MayRename(scope Scope, chat core.Chat) error {
	if strings.TrimSpace(chat.ProjectID) != scope.ProjectID {
		return fmt.Errorf("%w: chat %q belongs to another project", ErrScope, chat.ID)
	}
	if core.ChatRoleOf(chat) == core.ChatRoleBot {
		return fmt.Errorf("%w: the bot chat's title belongs to the project", ErrPolicy)
	}
	return nil
}

// ArchiveState is what a host knows about a chat when it describes what is
// still moving. Board carries the shared running/waiting facts; HostRunning
// lets a host add the states only it can see (a queued turn, a remote turn in
// flight); LiveRun marks a live hc worker.
type ArchiveState struct {
	Board       core.BoardChat
	HostRunning bool
	LiveRun     bool
}

// ArchiveActivity names what the chat is still doing, in the same short
// reason an archive menu shows beside its entry, or "" when the chat is
// settled. It is display state, not a refusal: archiving hides the chat and
// ends its hc workers.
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

// PlanArchive applies the shared chat_archive policy and returns whether the
// stamp must move. A running, waiting or busy chat may be archived too: the
// menu says what it is doing, and the archive path tears down its hc workers.
// Only the bot's own conversation is refused; restoring is always allowed. It
// is idempotent: a chat already in the requested state changes nothing.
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

// MayInterrupt is the chat_interrupt policy: only a work chat this bot
// created, and only while it is still running. A person's chat can never be
// interrupted, even if it is running.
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

// MayWatch is the chat_watch rule that needs no host state: the bot chat
// cannot watch itself, because watching yourself is an event loop.
func MayWatch(scope Scope, chat core.Chat) error {
	if chat.ID == scope.BotChatID {
		return fmt.Errorf("%w: a bot chat cannot watch itself", ErrPolicy)
	}
	return nil
}
