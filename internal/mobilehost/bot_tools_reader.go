package mobilehost

import (
	"context"

	"jijm/internal/core"
	"jijm/internal/core/bottools"
	"jijm/internal/memory"
)

var _ bottools.Reader = (*BotTools)(nil)
var _ bottools.HistoryChatSearcher = (*BotTools)(nil)

func (t *BotTools) SearchHistoryChatIDs(projectID, botID, terms string) ([]string, bool, error) {
	return t.docs.SearchHistoryChatIDs(projectID, botID, terms)
}

func (t *BotTools) HistoryRowsForChats(chatIDs []string) ([]core.BotHistoryRow, error) {
	return t.docs.BotHistoryRowsForChats(chatIDs)
}

func (t *BotTools) DeviceID() string {
	return t.docs.DeviceID()
}

func (t *BotTools) Projects() []core.Project {
	return t.docs.ProjectList()
}

func (t *BotTools) Chats() []core.Chat {
	return t.docs.ChatList()
}

func (t *BotTools) ChatItems(chatID string) ([]core.ChatItem, error) {
	return t.docs.LoadChatItems(chatID)
}

func (t *BotTools) BoardChat(chatID string) (core.BoardChat, bool) {
	meta, ok := t.docs.ChatMeta(chatID)
	if !ok {
		return core.BoardChat{}, false
	}
	return t.boardChat(meta), true
}

func (t *BotTools) BoardChats() []core.BoardChat {
	return t.boardChats()
}

func (t *BotTools) Runs() []core.Run {
	return t.runs()
}

func (t *BotTools) MemoryStore() (*memory.Store, error) {
	return t.memoryStore()
}

func (t *BotTools) HistoryRows(projectID, botID string) ([]core.BotHistoryRow, error) {
	return t.docs.BotHistoryRows(projectID, botID)
}

func (t *BotTools) Terminals(projectID string) []core.BotBoardTerminal {
	if t.cfg.Terminals == nil {
		return nil
	}
	return t.cfg.Terminals(projectID)
}

func (t *BotTools) TerminalTail(ctx context.Context, projectID, address string, lines int) (string, bool, error) {
	if t.cfg.ReadTerminal == nil {
		return "", false, ErrBotToolUnavailable
	}
	return t.cfg.ReadTerminal(ctx, projectID, address, lines)
}
