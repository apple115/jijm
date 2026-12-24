package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"jijm/internal/remote"
)

// The send outbox retired with the projection-as-data-source era:
// sends are document writes stamped queued and claimed by the bound
// host after sync, so there is no GUI-side send pump any more. Rows
// queued by older builds are imported into the document library once
// at startup (legacy_outbox_import.go). What remains here is the
// per-host pending-writes trigger and host chat materialization for
// live settings calls.

// newChatSettings snapshots the settings a local chat already holds, so the
// host's chat.new creates its row with them instead of replacing the choices
// made in this window with the host's defaults. Every field is sent: an
// empty engine, model, effort or mode is a real choice.
func newChatSettings(meta Chat) *remote.NewChatSettings {
	engine, model, effort, mode := meta.Engine, meta.Model, meta.Effort, meta.Mode
	return &remote.NewChatSettings{Engine: &engine, Model: &model, Effort: &effort, Mode: &mode}
}

// createHostChat materializes chatID on its host and returns the id the host
// settled on. A chat created in this window lives only in the projection until
// its first send reaches the host; every live chat write asks for the same
// creation first, so the host knows the chat.
func (a *App) createHostChat(link *remoteChatLink, chatID, projectID, title string, settings *remote.NewChatSettings) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	params := map[string]any{
		"project_id": projectID,
		"chat_id":    chatID,
	}
	if title = strings.TrimSpace(title); title != "" && !isDefaultChatTitle(title) {
		params["title"] = title
	}
	if settings != nil {
		params["settings"] = settings
	}
	var result struct {
		ChatID string `json:"chat_id"`
	}
	if err := link.Call(ctx, "chat.new", params, &result); err != nil {
		return "", err
	}
	adopted := strings.TrimSpace(result.ChatID)
	if adopted == "" {
		return "", errors.New("host 未返回会话 ID")
	}
	if adopted != chatID {
		if a.projection != nil {
			a.projection.RenameChat(chatID, adopted)
			a.projection.RenameOutboxChat(chatID, adopted)
		}
		oldID, newID := chatID, adopted
		a.submit(func() {
			if a.stopping {
				return
			}
			a.adoptHostChatID(oldID, newID)
		})
	}
	hostID := link.record.HostID
	a.submit(func() {
		if a.stopping {
			return
		}
		a.syncRemoteChatLink()
		if l := a.remoteChatLinkForHost(hostID); l != nil && l.ChatID() == adopted && l.projectedChatID != adopted {
			l.wakeWatch()
		}
	})
	return adopted, nil
}

// callChatSetting sends one live chat setting to the host. A chat created in
// this window lives only in the projection until its first send reaches the
// host; unknown_chat therefore materializes it first and retries once. The
// second result is the id the host settled on.
func (a *App) callChatSetting(ctx context.Context, link *remoteChatLink, method, chatID, projectID, title, value string, createSettings *remote.NewChatSettings) (remote.ChatSettings, string, error) {
	params := map[string]any{
		"chat_id": chatID,
		"value":   value,
	}
	var settings remote.ChatSettings
	err := link.Call(ctx, method, params, &settings)
	if !isRemoteUnknownChatError(err) {
		return settings, chatID, err
	}
	adopted, createErr := a.createHostChat(link, chatID, projectID, title, createSettings)
	if createErr != nil {
		return settings, chatID, createErr
	}
	params["chat_id"] = adopted
	err = link.Call(ctx, method, params, &settings)
	return settings, adopted, err
}

func (a *App) adoptHostChatID(oldID, newID string) {
	if oldID == "" || newID == "" || oldID == newID {
		return
	}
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
