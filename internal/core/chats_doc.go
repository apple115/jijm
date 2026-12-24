package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	// ChatsDoc is the hc document holding the chat list. Messages are not
	// stored there: Claude keeps the transcript and the sidecar resumes it
	// by session id (docs/architecture.md 8.4).
	ChatsDoc = "jijm.chats"
	// ChatsDocLimit is hc's value limit for one document.
	ChatsDocLimit = 1 << 20
	// ChatTitleRunes is how much of the first message a default title
	// keeps.
	ChatTitleRunes = 24
)

// Chat roles. A chat is one of three things: the person talking to jijm
// (user), the project bot's own conversation (bot), or a chat the bot
// opened to get work done (work). A chat written before the field existed has
// no role and is a user chat; nothing is migrated (docs/project-bot.md 7).
const (
	ChatRoleUser = "user"
	ChatRoleBot  = "bot"
	ChatRoleWork = "work"
)

// ChatRoleOf is a chat's role with the legacy default applied: an empty or
// unknown role reads as a user chat.
func ChatRoleOf(c Chat) string { return NormalizeChatRole(c.Role) }

// NormalizeStoredChatRole is the read rule for the stored value itself: it
// only trims and lowercases. An empty role stays empty, so a document written
// before roles existed is never rewritten just because it was read; ChatRoleOf
// is what makes such a chat a user chat.
func NormalizeStoredChatRole(role string) string {
	return strings.ToLower(strings.TrimSpace(role))
}

// NormalizeChatRole folds a stored role onto the three known values. Anything
// this build does not know reads as a user chat, so an older document never
// hides a chat from the person who wrote it.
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

// ChatsDocValue is the value stored under ChatsDoc.
type ChatsDocValue struct {
	Chats []Chat `json:"chats"`
}

// LoadChats reads the chat list and the version a later SaveChats must
// carry. A missing document is an empty list at version 0; a chat without
// a title keeps a stable "chat N" placeholder.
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

	// Keep each entry raw so a document written before Chat.Updated
	// existed can be told apart from one that explicitly stores zero.
	var doc struct {
		Chats []json.RawMessage `json:"chats"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, version, fmt.Errorf("decode chats: %w", err)
	}

	// A chat id is the jijm.chat label: exactly 8 lowercase hex. Drop an
	// unusable or duplicate entry rather than letting it collide with a
	// live chat's labels.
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
		// A legacy row has no role and reads as a user chat through
		// ChatRoleOf; the empty value is kept, so reading a document never
		// rewrites its rows. The bot fields are references, normalized but
		// never resolved here.
		c.Role = NormalizeStoredChatRole(c.Role)
		c.BotID = NormalizeChatRef(c.BotID)
		c.ParentChat = NormalizeChatRef(c.ParentChat)
		chats = append(chats, c)
	}
	// An old or hand-edited document may lack titles; give each one a
	// stable placeholder so the tab row and rename rule still work.
	for i := range chats {
		if chats[i].Title == "" {
			chats[i].Title = DefaultChatTitle(i + 1)
		}
	}
	return chats, version, nil
}

// SaveChats writes the list with the version LoadChats returned. A
// version conflict is merged three ways against baseline, the last list
// read from or written to the document: additions from both instances
// survive, a deletion applies only to an entry the other side left alone,
// and a same-id change on both sides resolves to the remote copy. The
// merged list is written back with the version just read if it differs
// from the remote list, up to DocSaveRetries times.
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

// MergeChats merges activity timestamps independently of the other fields.
// For a chat both sides still have, activity keeps the latest timestamp
// without creating a conflict with activity or a metadata edit. Disjoint
// field edits on both sides combine (see mergeEntryFields); only a true
// same-field divergence falls back to whole-entry remote-wins.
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

// ChatID is the identity a chats merge matches entries by.
func ChatID(c Chat) string { return c.ID }

// sameChatValues is SameChat with the activity timestamp ignored,
// for the merge's changed-or-not checks: a bare Updated bump (sync
// echo, display fill) must not make a side look edited.
func sameChatValues(a, b Chat) bool {
	a.Updated, b.Updated = 0, 0
	return SameChat(a, b)
}

// SameChat is the chat equality the three-way merge and the "did anything
// change" check use. Every field is comparable, so a struct comparison is the
// whole rule.
func SameChat(a, b Chat) bool { return a == b }

// CloneChats copies a chat list, keeping nil as nil.
func CloneChats(chats []Chat) []Chat {
	if chats == nil {
		return nil
	}
	return append([]Chat(nil), chats...)
}

// NewChatID is 8 lowercase hex, short enough for the doc and labels.
func NewChatID() string { return NewHexID(4) }

// ValidChatID reports whether id is an 8-hex chat id.
func ValidChatID(id string) bool { return IsHexID(id, 8) }

// DefaultChatTitle is the title a chat has before its first message.
func DefaultChatTitle(n int) string {
	return fmt.Sprintf("chat %d", n)
}

// IsDefaultChatTitle reports whether a title is still "chat N" or empty.
// Either is replaced by the first message.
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

// SidebarChatTitle is what a sidebar row shows. An automatic "chat N"
// reads as 新会话; a title a person or first message chose stays as saved.
func SidebarChatTitle(title string) string {
	if IsDefaultChatTitle(title) {
		return "新会话"
	}
	return strings.TrimSpace(title)
}

// ShortChatTitle turns a message into a tab title: one line, trimmed, at
// most ChatTitleRunes runes.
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

// ChatPrompt is appended to the supervisor prompt for one chat. It scopes
// every worker the orchestrator starts to this chat's run cards.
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
