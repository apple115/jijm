package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	ChatsDoc = "jijm.chats"

	ChatsDocLimit = 1 << 20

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

type ChatsDocValue struct {
	Chats []Chat `json:"chats"`
}

func LoadChats(ctx context.Context, docs DocStore) ([]Chat, uint64, error) {
	raw, version, err := docs.DocGet(ctx, ChatsDoc)
	if err != nil {
		if IsNotFound(err) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, version, nil
	}
	if len(raw) > ChatsDocLimit {
		return nil, version, fmt.Errorf("chats document is %d bytes; limit is %d",
			len(raw), ChatsDocLimit)
	}

	var doc struct {
		Chats []json.RawMessage `json:"chats"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, version, fmt.Errorf("decode chats: %w", err)
	}

	seen := make(map[string]bool, len(doc.Chats))
	chats := make([]Chat, 0, len(doc.Chats))
	for _, entry := range doc.Chats {
		var c Chat
		if err := json.Unmarshal(entry, &c); err != nil {
			return nil, version, fmt.Errorf("decode chat: %w", err)
		}
		var presence struct {
			Updated *int64 `json:"updated"`
		}
		_ = json.Unmarshal(entry, &presence)
		if presence.Updated == nil && c.Updated == 0 && c.Created > 0 {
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
	return chats, version, nil
}

func SaveChats(ctx context.Context, docs DocStore, chats []Chat, version uint64, baseline []Chat) (SaveResult[Chat], error) {
	local := CloneChats(chats)
	base := CloneChats(baseline)
	conflicts := 0

	for retry := 0; ; retry++ {
		value := ChatsDocValue{Chats: local}
		raw, err := json.Marshal(value)
		if err != nil {
			return SaveResult[Chat]{Items: local}, err
		}
		if len(raw) > ChatsDocLimit {
			return SaveResult[Chat]{Items: local}, fmt.Errorf(
				"chats document is %d bytes; limit is %d", len(raw), ChatsDocLimit)
		}

		newVersion, err := docs.DocSet(ctx, ChatsDoc, value, version)
		if err == nil {
			return SaveResult[Chat]{Version: newVersion, Items: local,
				Conflicts: conflicts}, nil
		}
		if !IsVersionConflict(err) {
			return SaveResult[Chat]{Items: local}, err
		}
		if retry >= DocSaveRetries {
			return SaveResult[Chat]{Items: local, Conflicts: conflicts},
				fmt.Errorf("chats document: %w after %d retries", err, DocSaveRetries)
		}

		remote, remoteVersion, readErr := LoadChats(ctx, docs)
		if readErr != nil {
			return SaveResult[Chat]{Items: local}, readErr
		}
		merged, mergedConflicts := MergeChats(base, local, remote)
		local = merged
		conflicts += mergedConflicts
		if SameDocList(merged, remote, ChatID, SameChat) {
			return SaveResult[Chat]{Version: remoteVersion, Items: remote,
				Conflicts: conflicts}, nil
		}
		base = CloneChats(remote)
		version = remoteVersion
	}
}

func MergeChats(base, local, remote []Chat) ([]Chat, int) {
	local = CloneChats(local)
	remote = CloneChats(remote)
	{
		baseByID := make(map[string]Chat, len(base))
		for _, chat := range base {
			baseByID[chat.ID] = chat
		}
		remoteIdx := make(map[string]int, len(remote))
		for i, chat := range remote {
			remoteIdx[chat.ID] = i
		}
		for i, l := range local {
			j, inRemote := remoteIdx[l.ID]
			if !inRemote {
				continue
			}
			b, inBase := baseByID[l.ID]
			r := remote[j]
			if sameChatValues(l, b) || sameChatValues(r, b) || sameChatValues(l, r) {
				continue
			}
			var baseEff Chat
			if inBase {
				baseEff = b
			}
			if combined, conflict := mergeEntryFields(baseEff, l, r); !conflict {
				local[i], remote[j] = combined, combined
			}
		}
	}
	localActivity := make(map[string]int64, len(local))
	remoteActivity := make(map[string]int64, len(remote))
	for _, chat := range local {
		localActivity[chat.ID] = chat.Updated
	}
	for _, chat := range remote {
		remoteActivity[chat.ID] = chat.Updated
	}
	merged, conflicts := MergeDocList(base, local, remote, ChatID, func(a, b Chat) bool {
		_, inLocal := localActivity[a.ID]
		_, inRemote := remoteActivity[a.ID]
		if inLocal && inRemote {
			a.Updated, b.Updated = 0, 0
		}
		return SameChat(a, b)
	})
	for i, chat := range merged {
		localUpdated, inLocal := localActivity[chat.ID]
		remoteUpdated, inRemote := remoteActivity[chat.ID]
		if inLocal && inRemote {
			merged[i].Updated = max(localUpdated, remoteUpdated)
		}
	}
	return merged, conflicts
}

func ChatID(c Chat) string { return c.ID }

func sameChatValues(a, b Chat) bool {
	a.Updated, b.Updated = 0, 0
	return SameChat(a, b)
}

func SameChat(a, b Chat) bool { return a == b }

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
