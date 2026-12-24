package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"jijm/internal/remote"
)

const outboxSendTimeout = 60 * time.Second

var (
	errOutboxBlobMissing            = errors.New("附件已丢失，请重新添加后发送")
	errOutboxAttachmentsUnsupported = errors.New("host 不支持文件附件，请升级 host")
	errOutboxBlobInvalid            = errors.New("附件存储地址无效，请重新添加后发送")
)

func (a *App) kickChatOutbox(c *chatState) {
	if a.projection == nil || c == nil {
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
	// Every online transition funnels through here (postOpen, the local
	// host watch, outbox kicks), so the durable pending queues replay
	// from here too — before the outbox-empty early return below, which
	// must not skip them when nothing is queued to send. The busy guard
	// in flushPendingHostWrites keeps these frequent triggers from
	// running two flushes for one host at once.
	a.flushPendingHostWrites(hostID, link)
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
		params, uploadErr := a.outboxChatSendParams(ctx, link, entry)
		var err error
		if uploadErr == nil {
			err = link.Call(ctx, "chat.send", params, nil)
		} else {
			err = uploadErr
		}
		cancel()
		if err == nil {
			a.projection.MarkOutboxSent(entry.ID)
			a.submit(func() { a.setOutboxRowState(entry, "queued", "") })
			continue
		}
		if errors.Is(err, errOutboxBlobMissing) || errors.Is(err, errOutboxAttachmentsUnsupported) || errors.Is(err, errOutboxBlobInvalid) {
			a.projection.MarkOutboxError(entry.ID, err.Error())
			a.submit(func() { a.setOutboxRowState(entry, "error", err.Error()) })
			return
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
	var settings *remote.NewChatSettings
	if meta, ok := a.projection.ChatMeta(entry.ChatID); ok {
		title = meta.Title
		settings = newChatSettings(meta)
	}
	if _, err := a.createHostChat(link, entry.ChatID, entry.ProjectID, title, settings); err != nil {
		a.projection.MarkOutboxError(entry.ID, err.Error())
		a.submit(func() { a.setOutboxRowState(entry, "error", err.Error()) })
		return false
	}
	a.projection.MarkOutboxQueued(entry.ID)
	return true
}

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
// its first send reaches the host; the send outbox and every live chat write
// ask for the same creation first, so the host knows the chat.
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

func outboxSendParams(entry projectionOutboxEntry) map[string]any {
	uploads := make([]remote.ChatImageUpload, 0, len(entry.Images))
	for _, image := range entry.Images {
		if len(image.Data) == 0 {
			continue
		}
		uploads = append(uploads, remote.ChatImageUpload{
			Name: image.Name, MediaType: image.MediaType, Data: image.Data,
		})
	}
	return outboxSendParamsWithImages(entry, uploads)
}

func outboxSendParamsWithImages(entry projectionOutboxEntry, uploads []remote.ChatImageUpload) map[string]any {
	params := map[string]any{
		"chat_id": entry.ChatID,
		"text":    entry.Text,
	}
	if entry.ID != "" {
		params["client_msg_id"] = entry.ID
	}
	if len(uploads) > 0 {
		params["images"] = uploads
	}
	return params
}

func outboxImageBlobID(image projectionImage, index int) string {
	if image.BlobID != "" {
		return image.BlobID
	}
	return chatBlobID(ChatImage{Name: image.Name, MediaType: image.MediaType, Data: image.Data}, index)
}

func (a *App) outboxImageData(image projectionImage, index int) ([]byte, error) {
	if len(image.Data) > 0 {
		return image.Data, nil
	}
	if a.localDocs == nil {
		return nil, errOutboxBlobMissing
	}
	id := outboxImageBlobID(image, index)
	data, missing, err := readChatBlobBytes(a.localDocs, id)
	if missing {
		return nil, errOutboxBlobMissing
	}
	if err != nil {
		return nil, fmt.Errorf("读取图片附件失败：%w", err)
	}
	return data, nil
}

func (a *App) outboxAttachmentData(attachment projectionAttachment) ([]byte, error) {
	if len(attachment.Data) > 0 {
		return attachment.Data, nil
	}
	if a.localDocs == nil || !remote.ValidBlobID(attachment.BlobID) {
		return nil, errOutboxBlobMissing
	}
	data, missing, err := readChatBlobBytes(a.localDocs, attachment.BlobID)
	if missing {
		return nil, errOutboxBlobMissing
	}
	if err != nil {
		return nil, fmt.Errorf("读取文件附件失败：%w", err)
	}
	return data, nil
}

// outboxChatSendParams separates binary upload from the control request on
// hosts that advertised blob_id attachments. Older hosts get the legacy
// inline form for pictures and no file attachments.
func (a *App) outboxChatSendParams(ctx context.Context, link *remoteChatLink, entry projectionOutboxEntry) (map[string]any, error) {
	if len(entry.Images) == 0 && len(entry.Attachments) == 0 {
		return outboxSendParamsWithImages(entry, nil), nil
	}
	if len(entry.Attachments) > 0 && !link.SupportsChatAttachments() {
		return nil, errOutboxAttachmentsUnsupported
	}
	if len(entry.Images) > 0 && !link.SupportsChatBlobImages() {
		if len(entry.Attachments) > 0 {
			return nil, errOutboxAttachmentsUnsupported
		}
		uploads := make([]remote.ChatImageUpload, 0, len(entry.Images))
		for i, image := range entry.Images {
			data, err := a.outboxImageData(image, i)
			if err != nil {
				return nil, err
			}
			uploads = append(uploads, remote.ChatImageUpload{
				Name: image.Name, MediaType: image.MediaType, Data: data,
			})
		}
		return outboxSendParamsWithImages(entry, uploads), nil
	}
	type blobNeed struct {
		id   string
		data func() ([]byte, error)
	}
	var needs []blobNeed
	params := outboxSendParamsWithImages(entry, nil)
	if len(entry.Images) > 0 {
		uploads := make([]remote.ChatImageUpload, len(entry.Images))
		for i, image := range entry.Images {
			id := outboxImageBlobID(image, i)
			if !remote.ValidBlobID(id) {
				return nil, errOutboxBlobInvalid
			}
			uploads[i] = remote.ChatImageUpload{BlobID: id, Name: image.Name, MediaType: image.MediaType}
			index := i
			needs = append(needs, blobNeed{id: id, data: func() ([]byte, error) {
				return a.outboxImageData(entry.Images[index], index)
			}})
		}
		params["images"] = uploads
	}
	if len(entry.Attachments) > 0 {
		uploads := make([]remote.ChatAttachmentUpload, len(entry.Attachments))
		for i, attachment := range entry.Attachments {
			if !remote.ValidBlobID(attachment.BlobID) {
				return nil, errOutboxBlobInvalid
			}
			uploads[i] = remote.ChatAttachmentUpload{
				BlobID: attachment.BlobID, Name: attachment.Name,
				MediaType: attachment.MediaType, Size: attachment.Size,
			}
			index := i
			needs = append(needs, blobNeed{id: attachment.BlobID, data: func() ([]byte, error) {
				return a.outboxAttachmentData(entry.Attachments[index])
			}})
		}
		params["attachments"] = uploads
	}
	ids := make([]string, 0, len(needs))
	seen := make(map[string]bool, len(needs))
	for _, need := range needs {
		if !seen[need.id] {
			seen[need.id] = true
			ids = append(ids, need.id)
		}
	}
	var check remote.BlobCheckResult
	if err := link.Call(ctx, "blob.check", map[string]any{"ids": ids}, &check); err != nil {
		return nil, err
	}
	missing := make(map[string]bool, len(check.Missing))
	for _, id := range check.Missing {
		missing[id] = true
	}
	uploaded := make(map[string]bool, len(check.Missing))
	for _, need := range needs {
		if !missing[need.id] || uploaded[need.id] {
			continue
		}
		data, err := need.data()
		if err != nil {
			return nil, err
		}
		if err := link.PutBlob(ctx, need.id, data); err != nil {
			return nil, err
		}
		uploaded[need.id] = true
	}
	return params, nil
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
