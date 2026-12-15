package app

import (
	"strings"

	"jijm/internal/core"
	"jijm/internal/remote"
)

func (a *App) ingestHostChats(hostID string, chats []remote.ChatSummary) {
	if a.projection == nil {
		return
	}
	chatsChanged, projectsChanged := a.projection.UpdateHostChats(hostID, chats)
	if chatsChanged {
		a.refreshChats()
	}
	if projectsChanged {
		a.refreshProjects()
	}
}

func (a *App) ingestHostProjects(hostID string, projects []remote.ProjectSummary) {
	if a.projection == nil {
		return
	}
	if !a.projection.UpdateHostProjects(hostID, projects) {
		return
	}
	a.refreshProjects()
}

// persistProjectionChat writes one chat's rows and the projection version
// they belong to. The version reaches the cache only after the rows, so a
// crash in between leaves a version behind the rows and the next open asks
// for a full snapshot.
func (a *App) persistProjectionChat(chatID string, version uint64, items []ChatItem) {
	if a.projection == nil {
		return
	}
	a.projection.QueueChatItems(chatID, items)
	a.projection.QueueChatVersion(chatID, version)
}

func (a *App) reconcileOutboxEcho(chatID string, incoming []remote.ChatItem) map[string]ChatItem {
	if a.projection == nil {
		return nil
	}
	entries := a.projection.OutboxForChat(chatID)
	if len(entries) == 0 {
		return nil
	}
	c := a.chatByID(chatID)
	if c == nil {
		return nil
	}
	used := make(map[int]bool, len(incoming))
	echoRows := make(map[string]ChatItem)
	removed := false
	for _, entry := range entries {
		if entry.State != outboxSent {
			continue
		}
		text := strings.TrimSpace(entry.Text)
		match := -1
		for i, item := range incoming {
			if used[i] || item.Kind != string(core.ChatUser) {
				continue
			}
			if strings.TrimSpace(item.Text) != text {
				continue
			}
			if len(entry.Images) > 0 && !item.HasImages {
				continue
			}
			if len(entry.Images) == 0 && item.HasImages {
				continue
			}
			if len(entry.Attachments) > 0 && !item.HasAttachments {
				continue
			}
			if len(entry.Attachments) == 0 && item.HasAttachments {
				continue
			}
			match = i
			break
		}
		if match < 0 {
			continue
		}
		used[match] = true
		a.projection.DeleteOutbox(entry.ID)
		kept := c.items[:0]
		for _, row := range c.items {
			if row.DocID == entry.ItemID || row.ID == entry.ItemID {
				echoRows[incoming[match].ID] = row
				removed = true
				continue
			}
			kept = append(kept, row)
		}
		c.items = kept
	}
	if removed {
		c.touchItems()
	}
	return echoRows
}

func (a *App) adoptHostChatID(oldID, newID string) {
	if a.projection == nil || oldID == "" || newID == "" || oldID == newID {
		return
	}
	a.projection.RenameChat(oldID, newID)
	a.projection.RenameOutboxChat(oldID, newID)
	c := a.chatByID(oldID)
	if c != nil {
		if other := a.chatByID(newID); other != nil && other != c {
			if len(other.items) == 0 && len(c.items) > 0 {
				other.items = c.items
				other.touchItems()
			}
			kept := a.chats[:0]
			for _, chat := range a.chats {
				if chat != c {
					kept = append(kept, chat)
				}
			}
			a.chats = kept
			a.stopChat(c)
			c = other
		} else {
			c.meta.ID = newID
		}
	}
	if a.activeChatID == oldID {
		a.activeChatID = newID
	}
	if a.startupChatID == oldID {
		a.startupChatID = newID
	}
	if a.restoreChatID == oldID {
		a.restoreChatID = newID
	}
	if a.unread != nil {
		if unread, ok := a.unread[oldID]; ok {
			delete(a.unread, oldID)
			a.unread[newID] = unread
		}
	}
	queueSettings(func(s *settingsState) {
		if s.ActiveChat == oldID {
			s.ActiveChat = newID
		}
	})
	a.saveChats()
	a.syncRemoteChatLink()
	if c != nil {
		if l := a.remoteChatLinkForHost(a.chatHostID(c)); l != nil && l.ChatID() == newID && l.projectedChatID != newID {
			l.wakeWatch()
		}
		a.mirrorActive(c)
	}
}
