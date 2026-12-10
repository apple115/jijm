package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"jijm/internal/remote"
)

const outboxSendTimeout = 60 * time.Second

func (a *App) kickChatOutbox(c *chatState) {
	if !a.guiClient || a.projection == nil || c == nil {
		return
	}
	hostID := a.chatHostID(c)
	if hostID == "" {
		return
	}
	a.flushOutboxHost(hostID)
}

func (a *App) flushOutboxHost(hostID string) {
	if a.projection == nil {
		return
	}
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		hostID = a.localExecutionHostID()
	}
	if hostID == "" {
		return
	}
	if hostID == a.localExecutionHostID() {
		a.projection.AssignOutboxHost("", hostID)
	}
	link := a.remoteChatLinkForHost(hostID)
	if link == nil || link.State() != remoteChatOnline {
		return
	}
	if a.outboxBusy == nil {
		a.outboxBusy = make(map[string]bool)
	}
	if a.outboxBusy[hostID] {
		return
	}
	if _, ok := a.projection.NextOutbox(hostID); !ok {
		return
	}
	a.outboxBusy[hostID] = true
	go a.runOutboxHost(hostID, link)
}

func (a *App) runOutboxHost(hostID string, link *remoteChatLink) {
	defer a.submit(func() {
		delete(a.outboxBusy, hostID)
		if a.stopping || a.projection == nil {
			return
		}
		if _, ok := a.projection.NextOutbox(hostID); ok {
			a.flushOutboxHost(hostID)
		}
	})
	for {
		entry, ok := a.projection.NextOutbox(hostID)
		if !ok {
			return
		}
		a.projection.MarkOutboxSending(entry.ID)
		ctx, cancel := context.WithTimeout(context.Background(), outboxSendTimeout)
		err := link.Call(ctx, "chat.send", outboxSendParams(entry), nil)
		cancel()
		if err == nil {
			a.projection.MarkOutboxSent(entry.ID)
			a.submit(func() { a.setOutboxRowState(entry, "queued", "") })
			continue
		}
		var protocolErr *remote.ProtocolError
		if !errors.As(err, &protocolErr) {
			a.projection.MarkOutboxQueued(entry.ID)
			a.scheduleOutboxRetry(hostID)
			return
		}
		switch protocolErr.Code {
		case "busy", "not_ready":
			a.projection.MarkOutboxQueued(entry.ID)
			a.scheduleOutboxRetry(hostID)
			return
		case "unknown_chat":
			if a.createHostChatForOutbox(link, entry) {
				continue
			}
			return
		default:
			errText := protocolErr.Message
			if errText == "" {
				errText = protocolErr.Code
			}
			a.projection.MarkOutboxError(entry.ID, errText)
			a.submit(func() { a.setOutboxRowState(entry, "error", errText) })
			return
		}
	}
}

func (a *App) createHostChatForOutbox(link *remoteChatLink, entry projectionOutboxEntry) bool {
	title := ""
	if meta, ok := a.projection.ChatMeta(entry.ChatID); ok {
		title = meta.Title
	}
	if _, err := a.createHostChat(link, entry.ChatID, entry.ProjectID, title); err != nil {
		a.projection.MarkOutboxError(entry.ID, err.Error())
		a.submit(func() { a.setOutboxRowState(entry, "error", err.Error()) })
		return false
	}
	a.projection.MarkOutboxQueued(entry.ID)
	return true
}

// createHostChat materializes chatID on its host and returns the id the host
// settled on. A chat created in this window lives only in the projection until
// its first send reaches the host; the send outbox and every live chat write
// ask for the same creation first, so the host knows the chat.
func (a *App) createHostChat(link *remoteChatLink, chatID, projectID, title string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	params := map[string]any{
		"project_id": projectID,
		"chat_id":    chatID,
	}
	if title = strings.TrimSpace(title); title != "" && !isDefaultChatTitle(title) {
		params["title"] = title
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
func (a *App) callChatSetting(ctx context.Context, link *remoteChatLink, method, chatID, projectID, title, value string) (remote.ChatSettings, string, error) {
	params := map[string]any{
		"chat_id": chatID,
		"value":   value,
	}
	var settings remote.ChatSettings
	err := link.Call(ctx, method, params, &settings)
	if !isRemoteUnknownChatError(err) {
		return settings, chatID, err
	}
	adopted, createErr := a.createHostChat(link, chatID, projectID, title)
	if createErr != nil {
		return settings, chatID, createErr
	}
	params["chat_id"] = adopted
	err = link.Call(ctx, method, params, &settings)
	return settings, adopted, err
}

func outboxSendParams(entry projectionOutboxEntry) map[string]any {
	params := map[string]any{
		"chat_id": entry.ChatID,
		"text":    entry.Text,
	}
	if entry.ID != "" {
		params["client_msg_id"] = entry.ID
	}
	if len(entry.Images) > 0 {
		uploads := make([]remote.ChatImageUpload, 0, len(entry.Images))
		for _, image := range entry.Images {
			if len(image.Data) == 0 {
				continue
			}
			uploads = append(uploads, remote.ChatImageUpload{
				Name: image.Name, MediaType: image.MediaType, Data: image.Data,
			})
		}
		if len(uploads) > 0 {
			params["images"] = uploads
		}
	}
	return params
}

func (a *App) scheduleOutboxRetry(hostID string) {
	time.AfterFunc(1500*time.Millisecond, func() {
		a.submit(func() {
			if !a.stopping {
				a.flushOutboxHost(hostID)
			}
		})
	})
}

func (a *App) setOutboxRowState(entry projectionOutboxEntry, state, errText string) {
	c := a.chatByID(entry.ChatID)
	if c == nil {
		for _, chat := range a.chats {
			for _, row := range chat.items {
				if row.DocID == entry.ItemID || row.ID == entry.ItemID {
					c = chat
					break
				}
			}
			if c != nil {
				break
			}
		}
	}
	if c == nil {
		return
	}
	for i := range c.items {
		if c.items[i].DocID != entry.ItemID && c.items[i].ID != entry.ItemID {
			continue
		}
		c.items[i].ExecState = state
		c.items[i].ExecError = errText
		c.touchItems()
		a.mirrorActive(c)
		return
	}
}
