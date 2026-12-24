package hostcore

import (
	"context"
	"encoding/json"
	"fmt"

	"jijm/internal/core"
	"jijm/internal/model"
)

var _ core.ChatDocBackend = (*ChatRuntime)(nil)

// SetDocChangeBroadcaster installs the callback DocumentsChanged invokes
// for every local document change (docID "workspace" or "chat-<id>", the
// ids localstore's document-change hook reports). The composition root
// (cmd/jijm-host) wires it to the remote server's docs.changed broadcast;
// nil disables broadcasting. It is safe to call concurrently with
// DocumentsChanged.
func (r *ChatRuntime) SetDocChangeBroadcaster(fn func(docID string)) {
	if r == nil {
		return
	}
	r.docChangeMu.Lock()
	defer r.docChangeMu.Unlock()
	r.docChangeBroadcaster = fn
}

// broadcastDocChanged delivers one document change to the installed
// broadcaster, if any.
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

// docService is the local document store the chat document channel
// delegates to. The channel never touches r.chats: every method is a
// plain DocService call, safe on any goroutine because the service
// serializes its own locking and may block on disk IO.
func (r *ChatRuntime) docService() (core.DocService, error) {
	if r == nil || r.cfg.Docs == nil {
		return nil, model.ErrNotReady
	}
	return r.cfg.Docs, nil
}

// DocGet reads one local document (the chats or projects list) and its
// CAS version from the document store.
func (r *ChatRuntime) DocGet(name string) (json.RawMessage, uint64, error) {
	svc, err := r.docService()
	if err != nil {
		return nil, 0, err
	}
	return svc.DocGet(context.Background(), name)
}

// DocSetRaw writes one local document from its raw JSON value. The
// value is decoded into the typed document value DocSet supports
// (core.ChatsDocValue for the chats document, core.ProjectsDocValue
// for the projects document, mirroring localstore.Service.DocSet's
// type switch) and applied under the caller's CAS version.
func (r *ChatRuntime) DocSetRaw(name string, value json.RawMessage, version uint64) (uint64, error) {
	svc, err := r.docService()
	if err != nil {
		return 0, err
	}
	ctx := context.Background()
	switch name {
	case core.ChatsDoc:
		var doc core.ChatsDocValue
		if err := json.Unmarshal(value, &doc); err != nil {
			return 0, fmt.Errorf("hostcore: decode %s: %w", name, err)
		}
		return svc.DocSet(ctx, name, doc, version)
	case core.ProjectsDoc:
		var doc core.ProjectsDocValue
		if err := json.Unmarshal(value, &doc); err != nil {
			return 0, fmt.Errorf("hostcore: decode %s: %w", name, err)
		}
		return svc.DocSet(ctx, name, doc, version)
	default:
		return 0, fmt.Errorf("hostcore: unknown document %q", name)
	}
}

// AppendChatDocItem appends one item to a chat's document and returns
// the stored item's document id. A user item arriving over the doc
// channel is a deposit for the bound host's executor, so it is marked
// queued in the append batch: the store stamps the author with its own
// device id, and the executor takes own-authored rows only when they
// were explicitly queued — without the mark a desktop send would sit in
// the document forever, never claimed and never answered.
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

// SetChatDocItemText replaces one chat document item's text.
func (r *ChatRuntime) SetChatDocItemText(chatID, itemID, text string) error {
	svc, err := r.docService()
	if err != nil {
		return err
	}
	return svc.SetChatItemText(chatID, itemID, text)
}

// SetChatDocItemFields applies field-level edits to one chat document
// item.
func (r *ChatRuntime) SetChatDocItemFields(chatID, itemID string, fields map[string]any) error {
	svc, err := r.docService()
	if err != nil {
		return err
	}
	return svc.SetChatItemFields(chatID, itemID, fields)
}

// RetryChatDocItem re-queues one failed chat document item and returns
// its new attempt number.
func (r *ChatRuntime) RetryChatDocItem(chatID, itemID string) (int, error) {
	svc, err := r.docService()
	if err != nil {
		return 0, err
	}
	return svc.RetryChatItem(chatID, itemID)
}

// CreateChatRow inserts one chat row into the workspace document.
func (r *ChatRuntime) CreateChatRow(chat core.Chat) error {
	svc, err := r.docService()
	if err != nil {
		return err
	}
	return svc.CreateChatRow(chat)
}

// UpsertProject inserts or updates one project row in the workspace
// document.
func (r *ChatRuntime) UpsertProject(project core.Project) error {
	svc, err := r.docService()
	if err != nil {
		return err
	}
	return svc.UpsertProject(project)
}

// RebindChatHost moves one chat's host binding to hostID.
func (r *ChatRuntime) RebindChatHost(chatID, hostID string) error {
	svc, err := r.docService()
	if err != nil {
		return err
	}
	return svc.RebindChatHost(chatID, hostID)
}

// RebindProjectHost moves one project and its following chats to
// hostID, returning the moved chat ids.
func (r *ChatRuntime) RebindProjectHost(projectID, hostID string) ([]string, error) {
	svc, err := r.docService()
	if err != nil {
		return nil, err
	}
	return svc.RebindProjectHost(projectID, hostID)
}

// ChatDocMeta reads one chat's workspace row; ok is false for an
// unknown or deleted chat.
func (r *ChatRuntime) ChatDocMeta(chatID string) (core.Chat, bool) {
	svc, err := r.docService()
	if err != nil {
		return core.Chat{}, false
	}
	return svc.ChatMeta(chatID)
}

// ChatDocList is every live chat row in the workspace document.
func (r *ChatRuntime) ChatDocList() []core.Chat {
	svc, err := r.docService()
	if err != nil {
		return nil
	}
	return svc.ChatList()
}

// ProjectDocList is every live project row in the workspace document.
func (r *ChatRuntime) ProjectDocList() []core.Project {
	svc, err := r.docService()
	if err != nil {
		return nil
	}
	return svc.ProjectList()
}

// ChatDocHostBinding resolves the host a new chat in projectID binds
// to, and that host's display name (empty for the local host).
func (r *ChatRuntime) ChatDocHostBinding(projectID string) (string, string) {
	svc, err := r.docService()
	if err != nil {
		return "", ""
	}
	return svc.ChatHostBinding(projectID)
}

// ProjectDocHostBinding is the host a project's chats follow.
func (r *ChatRuntime) ProjectDocHostBinding(projectID string) string {
	svc, err := r.docService()
	if err != nil {
		return ""
	}
	return svc.ProjectHostBinding(projectID)
}

// ProjectDocDeleted reports whether the workspace document holds a
// tombstone for projectID.
func (r *ChatRuntime) ProjectDocDeleted(projectID string) bool {
	svc, err := r.docService()
	if err != nil {
		return false
	}
	return svc.ProjectDeleted(projectID)
}

// HostDocName is hostID's display name; empty for the local host.
func (r *ChatRuntime) HostDocName(hostID string) string {
	svc, err := r.docService()
	if err != nil {
		return ""
	}
	return svc.HostName(hostID)
}

// ChatDocTitle reads one chat's title; ok is false for an unknown or
// deleted chat.
func (r *ChatRuntime) ChatDocTitle(chatID string) (string, bool) {
	svc, err := r.docService()
	if err != nil {
		return "", false
	}
	return svc.ChatTitle(chatID)
}
