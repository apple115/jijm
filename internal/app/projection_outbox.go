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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	params := map[string]any{
		"project_id": entry.ProjectID,
		"chat_id":    entry.ChatID,
	}
	if meta, ok := a.projection.ChatMeta(entry.ChatID); ok {
		if title := strings.TrimSpace(meta.Title); title != "" && !isDefaultChatTitle(title) {
			params["title"] = title
		}
		params["auto_title"] = meta.AutoTitle
	}
	var result struct {
		ChatID string `json:"chat_id"`
	}
	if err := link.Call(ctx, "chat.new", params, &result); err != nil {
		a.projection.MarkOutboxError(entry.ID, err.Error())
		a.submit(func() { a.setOutboxRowState(entry, "error", err.Error()) })
		return false
	}
	if strings.TrimSpace(result.ChatID) == "" {
		a.projection.MarkOutboxError(entry.ID, "host 未返回会话 ID")
		return false
	}
	if result.ChatID == entry.ChatID {
		a.projection.MarkOutboxQueued(entry.ID)
		chatID, hostID := entry.ChatID, link.record.HostID
		a.submit(func() {
			if a.stopping {
				return
			}
			a.syncRemoteChatLink()
			if l := a.remoteChatLinkForHost(hostID); l != nil && l.ChatID() == chatID && l.projectedChatID != chatID {
				l.wakeWatch()
			}
		})
		return true
	}
	a.projection.RenameChat(entry.ChatID, result.ChatID)
	a.projection.RenameOutboxChat(entry.ChatID, result.ChatID)
	a.projection.MarkOutboxQueued(entry.ID)
	oldID, newID := entry.ChatID, result.ChatID
	a.submit(func() { a.adoptHostChatID(oldID, newID) })
	return true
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
