package hostcore

import (
	"context"
	"encoding/json"
	"errors"

	"jijm/internal/core"
	"jijm/internal/model"
)

var _ core.ChatDocBackend = (*ChatRuntime)(nil)

func (r *ChatRuntime) SetDocChangeBroadcaster(fn func(docID string)) {
	if r == nil {
		return
	}
	r.docChangeMu.Lock()
	defer r.docChangeMu.Unlock()
	r.docChangeBroadcaster = fn
}

func (r *ChatRuntime) broadcastDocChanged(docID string) {
	if r == nil {
		return
	}
	r.docChangeMu.Lock()
	fn := r.docChangeBroadcaster
	r.docChangeMu.Unlock()
	if fn != nil {
		fn(docID)
	}
}

func (r *ChatRuntime) docService() (core.DocService, error) {
	if r == nil || r.cfg.Docs == nil {
		return nil, model.ErrNotReady
	}
	return r.cfg.Docs, nil
}

func (r *ChatRuntime) DocGet(name string) (json.RawMessage, uint64, error) {
	svc, err := r.docService()
	if err != nil {
		return nil, 0, err
	}
	return svc.DocGet(context.Background(), name)
}

func (r *ChatRuntime) UpdateChatFields(chat core.Chat) error {
	svc, err := r.docService()
	if err != nil {
		return err
	}
	return svc.UpdateChatFields(chat)
}

func (r *ChatRuntime) AppendChatDocItem(chatID string, item core.ChatItem) (string, error) {
	svc, err := r.docService()
	if err != nil {
		return "", err
	}
	if item.Kind == core.ChatUser {
		item.ExecState = "queued"
	}
	return svc.AppendChatItem(chatID, item)
}

func (r *ChatRuntime) SetChatDocItemText(chatID, itemID, text string) error {
	svc, err := r.docService()
	if err != nil {
		return err
	}
	return svc.SetChatItemText(chatID, itemID, text)
}

func (r *ChatRuntime) SetChatDocItemFields(chatID, itemID string, fields map[string]any) error {
	svc, err := r.docService()
	if err != nil {
		return err
	}
	return svc.SetChatItemFields(chatID, itemID, fields)
}

func (r *ChatRuntime) RetryChatDocItem(chatID, itemID string) (int, error) {
	svc, err := r.docService()
	if err != nil {
		return 0, err
	}
	return svc.RetryChatItem(chatID, itemID)
}

func (r *ChatRuntime) CreateChatRow(chat core.Chat) error {
	svc, err := r.docService()
	if err != nil {
		return err
	}
	return svc.CreateChatRow(chat)
}

func (r *ChatRuntime) UpsertProject(project core.Project) error {
	svc, err := r.docService()
	if err != nil {
		return err
	}
	return svc.UpsertProject(project)
}

func (r *ChatRuntime) RemoveProject(projectID string) error {
	svc, err := r.docService()
	if err != nil {
		return err
	}
	return svc.RemoveProject(projectID)
}

func (r *ChatRuntime) RebindChatHost(chatID, hostID string) error {
	svc, err := r.docService()
	if err != nil {
		return err
	}
	return svc.RebindChatHost(chatID, hostID)
}

func (r *ChatRuntime) RebindProjectHost(projectID, hostID string) ([]string, error) {
	svc, err := r.docService()
	if err != nil {
		return nil, err
	}
	return svc.RebindProjectHost(projectID, hostID)
}

func (r *ChatRuntime) ChatDocMeta(chatID string) (core.Chat, bool) {
	svc, err := r.docService()
	if err != nil {
		return core.Chat{}, false
	}
	return svc.ChatMeta(chatID)
}

func (r *ChatRuntime) ChatDocList() []core.Chat {
	svc, err := r.docService()
	if err != nil {
		return nil
	}
	return svc.ChatList()
}

func (r *ChatRuntime) ProjectDocList() []core.Project {
	svc, err := r.docService()
	if err != nil {
		return nil
	}
	return svc.ProjectList()
}

type assetDocService interface {
	Assets() []core.Asset
	UpsertAsset(core.Asset) error
	DeleteAsset(string) error
}

func (r *ChatRuntime) AssetDocList() []core.Asset {
	svc, err := r.docService()
	if err != nil {
		return nil
	}
	as, ok := svc.(assetDocService)
	if !ok {
		return nil
	}
	return as.Assets()
}

func (r *ChatRuntime) UpsertAsset(asset core.Asset) error {
	svc, err := r.docService()
	if err != nil {
		return err
	}
	as, ok := svc.(assetDocService)
	if !ok {
		return errors.New("hostcore: asset store unavailable")
	}
	return as.UpsertAsset(asset)
}

func (r *ChatRuntime) DeleteAsset(assetID string) error {
	svc, err := r.docService()
	if err != nil {
		return err
	}
	as, ok := svc.(assetDocService)
	if !ok {
		return errors.New("hostcore: asset store unavailable")
	}
	return as.DeleteAsset(assetID)
}

func (r *ChatRuntime) ChatDocHostBinding(projectID string) (string, string) {
	svc, err := r.docService()
	if err != nil {
		return "", ""
	}
	return svc.ChatHostBinding(projectID)
}

func (r *ChatRuntime) ProjectDocHostBinding(projectID string) string {
	svc, err := r.docService()
	if err != nil {
		return ""
	}
	return svc.ProjectHostBinding(projectID)
}

func (r *ChatRuntime) ProjectDocDeleted(projectID string) bool {
	svc, err := r.docService()
	if err != nil {
		return false
	}
	return svc.ProjectDeleted(projectID)
}

func (r *ChatRuntime) HostDocName(hostID string) string {
	svc, err := r.docService()
	if err != nil {
		return ""
	}
	return svc.HostName(hostID)
}

func (r *ChatRuntime) ChatDocTitle(chatID string) (string, bool) {
	svc, err := r.docService()
	if err != nil {
		return "", false
	}
	return svc.ChatTitle(chatID)
}

func (r *ChatRuntime) LoadChatDocItemsPage(chatID string, beforeIndex, limit int) (core.ChatItemsPage, error) {
	svc, err := r.docService()
	if err != nil {
		return core.ChatItemsPage{}, err
	}
	return svc.LoadChatItemsPage(chatID, beforeIndex, limit)
}

func (r *ChatRuntime) SearchChatDocItems(chatID, query string, limit int) ([]core.ChatInThreadMatch, error) {
	svc, err := r.docService()
	if err != nil {
		return nil, err
	}
	return svc.SearchChatItemsInChat(chatID, query, limit)
}

func (r *ChatRuntime) ChatDocTurnSummaries(chatID string) ([]core.ChatTurnSummary, error) {
	svc, err := r.docService()
	if err != nil {
		return nil, err
	}
	return svc.ChatTurnSummaries(chatID)
}

func (r *ChatRuntime) ChatDocFileChanges(chatID string) ([]core.ChatFileRef, error) {
	svc, err := r.docService()
	if err != nil {
		return nil, err
	}
	return svc.ChatFileChanges(chatID)
}

func (r *ChatRuntime) LoadChatDocSnapshot(chatID, snapshotID string) ([]byte, bool, error) {
	svc, err := r.docService()
	if err != nil {
		return nil, false, err
	}
	return svc.LoadChatSnapshot(chatID, snapshotID)
}
