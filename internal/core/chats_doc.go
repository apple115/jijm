package core

import (
	"context"
	"fmt"
	"strings"
)

const (
	ChatsDoc = "jijm.chats"

	ChatTitleRunes = 24
)

const (
	ChatRoleUser = "user"
	ChatRoleBot  = "bot"
	ChatRoleWork = "work"
)

func ChatRoleOf(c Chat) string { return NormalizeChatRole(c.Role) }

func NormalizeStoredChatRole(role string) string {
	return strings.ToLower(strings.TrimSpace(role))
}

func NormalizeChatRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case ChatRoleBot:
		return ChatRoleBot
	case ChatRoleWork:
		return ChatRoleWork
	default:
		return ChatRoleUser
	}
}

func NormalizeChats(in []Chat) []Chat {
	seen := make(map[string]bool, len(in))
	chats := make([]Chat, 0, len(in))
	for _, c := range in {
		if c.Updated == 0 && c.Created > 0 {
			c.Updated = c.Created * 1000
		}
		c.ID = strings.ToLower(strings.TrimSpace(c.ID))
		if !ValidChatID(c.ID) || seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		c.Title = strings.TrimSpace(c.Title)
		c.SessionID = strings.TrimSpace(c.SessionID)
		c.ProjectID = strings.TrimSpace(c.ProjectID)
		c.RepoPath = strings.TrimSpace(c.RepoPath)
		c.WorktreePath = strings.TrimSpace(c.WorktreePath)
		c.Role = NormalizeStoredChatRole(c.Role)
		c.BotID = NormalizeChatRef(c.BotID)
		c.ParentChat = NormalizeChatRef(c.ParentChat)
		chats = append(chats, c)
	}
	for i := range chats {
		if chats[i].Title == "" {
			chats[i].Title = DefaultChatTitle(i + 1)
		}
	}
	return chats
}

func LoadChats(ctx context.Context, docs DocStore) ([]Chat, error) {
	chats, err := docs.LoadChats(ctx)
	if err != nil {
		if IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(chats) == 0 {
		return nil, nil
	}
	return NormalizeChats(chats), nil
}

func CloneChats(chats []Chat) []Chat {
	if chats == nil {
		return nil
	}
	return append([]Chat(nil), chats...)
}

func NewChatID() string { return NewHexID(4) }

func ValidChatID(id string) bool { return IsHexID(id, 8) }

func DefaultChatTitle(n int) string {
	return fmt.Sprintf("chat %d", n)
}

func IsDefaultChatTitle(title string) bool {
	title = strings.TrimSpace(title)
	if title == "" {
		return true
	}
	rest, ok := strings.CutPrefix(title, "chat ")
	if !ok || rest == "" {
		return false
	}
	for _, r := range rest {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func SidebarChatTitle(title string) string {
	if IsDefaultChatTitle(title) {
		return "新会话"
	}
	return strings.TrimSpace(title)
}

func ShortChatTitle(text string) string {
	text = strings.ReplaceAll(text, "\r", " ")
	text = strings.ReplaceAll(text, "\n", " ")
	text = strings.Join(strings.Fields(text), " ")
	r := []rune(text)
	if len(r) > ChatTitleRunes {
		return string(r[:ChatTitleRunes])
	}
	return text
}

func ChatPrompt(c Chat) string {
	if strings.TrimSpace(c.ID) == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nActive chat: ")
	b.WriteString(c.Title)
	b.WriteString("\nChat id: ")
	b.WriteString(c.ID)
	b.WriteString("\nEvery worker you start belongs to this chat:\n")
	b.WriteString("- add --label jijm.chat=")
	b.WriteString(c.ID)
	b.WriteString("\n- find them with hc ls --label jijm.chat=")
	b.WriteString(c.ID)
	b.WriteString("\n")
	b.WriteString("- use this chat's runs for follow-up; do not move them to another chat\n")
	return b.String()
}
