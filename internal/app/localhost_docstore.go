package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"jijm/internal/blobstore"
	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/localstore"
	"jijm/internal/remote"
)

type localDocCaller interface {
	Call(ctx context.Context, method string, params, result any) error
	PutBlob(ctx context.Context, id string, data []byte) error
}

type localHostDocStore struct {
	caller   localDocCaller
	endpoint remote.LocalEndpoint

	cacheDir string

	mu             sync.Mutex
	docChangeHook  func(string)
	blobStoredHook func(string)
	writeErrorHook func(error)
	blobPruneLogf  func(string, ...any)

	chatBindings    map[string]localHostBinding
	projectBindings map[string]string
	projectDeleted  map[string]bool
	hostNames       map[string]string
}

var _ localDocsAPI = (*localHostDocStore)(nil)

var errLocalHostDocUnsupported = errors.New("localhostdoc: operation not supported by the local host doc channel")

const localHostDocTimeout = 10 * time.Second

func newLocalHostDocStore(caller localDocCaller, endpoint remote.LocalEndpoint, cacheDir string) *localHostDocStore {
	endpoint.HostID = strings.TrimSpace(endpoint.HostID)
	endpoint.WorkspaceID = strings.TrimSpace(endpoint.WorkspaceID)
	return &localHostDocStore{caller: caller, endpoint: endpoint, cacheDir: cacheDir}
}

type lazyLocalHostDocCaller struct {
	app    *App
	hostID string
}

func (c lazyLocalHostDocCaller) Call(ctx context.Context, method string, params, result any) error {
	if c.app == nil {
		return errRemoteChatOffline
	}
	link := c.app.remoteChatLinkForHost(c.hostID)
	if link == nil {
		return errRemoteChatOffline
	}
	return link.Call(ctx, method, params, result)
}

func (c lazyLocalHostDocCaller) PutBlob(ctx context.Context, id string, data []byte) error {
	if c.app == nil {
		return errRemoteChatOffline
	}
	link := c.app.remoteChatLinkForHost(c.hostID)
	if link == nil {
		return errRemoteChatOffline
	}
	return link.PutBlob(ctx, id, data)
}

func (s *localHostDocStore) call(method string, params, result any) error {
	return s.callCtx(context.Background(), method, params, result)
}

func (s *localHostDocStore) callCtx(ctx context.Context, method string, params, result any) error {
	if s == nil || s.caller == nil {
		return errRemoteChatOffline
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, localHostDocTimeout)
	defer cancel()
	return s.caller.Call(ctx, method, params, result)
}

func (s *localHostDocStore) notifyDocChanged(docID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	hook := s.docChangeHook
	s.mu.Unlock()
	if hook != nil {
		hook(docID)
	}
}

func (a *App) loadLocalHostDocsOnOpen(hostID string) {
	if a == nil {
		return
	}
	store, ok := a.localDocs.(*localHostDocStore)
	if !ok || store == nil {
		return
	}
	if store.endpoint.HostID != "" && store.endpoint.HostID != strings.TrimSpace(hostID) {
		return
	}
	a.loadChats()
	a.loadProjects()
	a.loadWebAssets()
}

func (s *localHostDocStore) effectiveEndpoint() remote.LocalEndpoint {
	if s.endpoint.HostID != "" || s.endpoint.WorkspaceID != "" {
		return s.endpoint
	}
	if lazy, ok := s.caller.(lazyLocalHostDocCaller); ok && lazy.app != nil && lazy.app.localHostEndpoint != nil {
		return *lazy.app.localHostEndpoint
	}
	return s.endpoint
}

func (s *localHostDocStore) DeviceID() string {
	if id := s.effectiveEndpoint().HostID; id != "" {
		return id
	}
	return ""
}

func (s *localHostDocStore) WorkspaceID() string { return s.effectiveEndpoint().WorkspaceID }

func (s *localHostDocStore) Dir() string { return s.cacheDir }

func (s *localHostDocStore) Close() error { return nil }

func (s *localHostDocStore) SetReplicaHost(string) {}

func (s *localHostDocStore) SetActiveChatDoc(string) {}

// EvictIdleDocs is a no-op for the proxy: it holds no loaded docs, and the
// host-side service runs regardless of this window's visibility.
func (s *localHostDocStore) EvictIdleDocs() {}

func (s *localHostDocStore) SweepOrphanBlobsAsync(time.Duration, func(error)) {}

func (s *localHostDocStore) SetDocumentChangeHook(fn func(string)) {
	s.mu.Lock()
	s.docChangeHook = fn
	s.mu.Unlock()
}

func (s *localHostDocStore) SetBlobStoredHook(fn func(string)) {
	s.mu.Lock()
	s.blobStoredHook = fn
	s.mu.Unlock()
}

func (s *localHostDocStore) SetWriteErrorHook(fn func(error)) {
	s.mu.Lock()
	s.writeErrorHook = fn
	s.mu.Unlock()
}

func (s *localHostDocStore) SetBlobPruneLogf(fn func(string, ...any)) {
	s.mu.Lock()
	s.blobPruneLogf = fn
	s.mu.Unlock()
}

func (s *localHostDocStore) DocGet(ctx context.Context, name string) (json.RawMessage, uint64, error) {
	var result struct {
		Value   json.RawMessage `json:"value"`
		Version uint64          `json:"version"`
	}
	if err := s.callCtx(ctx, "docs.get", map[string]any{"name": name}, &result); err != nil {
		return nil, 0, err
	}
	return result.Value, result.Version, nil
}

func (s *localHostDocStore) LoadChats(ctx context.Context) ([]core.Chat, error) {
	var result struct {
		Chats []core.Chat `json:"chats"`
	}
	if err := s.callCtx(ctx, "chat.doc_list", map[string]any{}, &result); err != nil {
		return nil, err
	}
	return result.Chats, nil
}

func (s *localHostDocStore) LoadProjects(ctx context.Context) ([]core.Project, error) {
	var result struct {
		Projects []core.ProjectWire `json:"projects"`
	}
	if err := s.callCtx(ctx, "project.doc_list", map[string]any{}, &result); err != nil {
		return nil, err
	}
	out := make([]core.Project, 0, len(result.Projects))
	for _, wire := range result.Projects {
		project := wire.Project
		project.HostID = wire.HostID
		out = append(out, project)
	}
	return out, nil
}

func (s *localHostDocStore) UpdateChatFields(chat core.Chat) error {
	if err := s.call("chat.doc_update_chat", map[string]any{"chat": chat}, nil); err != nil {
		return err
	}
	s.notifyDocChanged(syncWorkspaceDoc)
	return nil
}

func (s *localHostDocStore) RemoveProject(id string) error {
	if err := s.call("chat.doc_delete_project", map[string]any{"project_id": id}, nil); err != nil {
		return err
	}
	s.clearBindingCaches()
	s.notifyDocChanged(syncWorkspaceDoc)
	return nil
}

func (s *localHostDocStore) logReadError(method string, err error) {
	if err == nil || errors.Is(err, errRemoteChatOffline) || errors.Is(err, context.Canceled) {
		return
	}
	log.Printf("localhostdoc: %s: %v", method, err)
}

func (s *localHostDocStore) ChatList() []core.Chat {
	chats, err := s.LoadChats(context.Background())
	if err != nil {
		s.logReadError("chat.doc_list", err)
		return nil
	}
	return chats
}

func (s *localHostDocStore) ProjectList() []core.Project {
	projects, err := s.LoadProjects(context.Background())
	if err != nil {
		s.logReadError("project.doc_list", err)
		return nil
	}
	return projects
}

func (s *localHostDocStore) ChatMeta(chatID string) (core.Chat, bool) {
	var result struct {
		Chat  core.Chat `json:"chat"`
		OK    bool      `json:"ok"`
		Found bool      `json:"found"`
	}
	if err := s.call("chat.doc_meta", map[string]any{"chat_id": chatID}, &result); err != nil {
		s.logReadError("chat.doc_meta", err)
		return core.Chat{}, false
	}
	return result.Chat, result.OK || result.Found
}

func (s *localHostDocStore) ChatTitle(chatID string) (string, bool) {
	var result struct {
		Title string `json:"title"`
		OK    bool   `json:"ok"`
		Found bool   `json:"found"`
	}
	if err := s.call("chat.doc_title", map[string]any{"chat_id": chatID}, &result); err != nil {
		s.logReadError("chat.doc_title", err)
		return "", false
	}
	return result.Title, result.OK || result.Found
}

type localHostBinding struct {
	hostID string
	name   string
}

func (s *localHostDocStore) InvalidateBindingCaches() {
	if s == nil {
		return
	}
	s.clearBindingCaches()
}

func (s *localHostDocStore) clearBindingCaches() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chatBindings = nil
	s.projectBindings = nil
	s.projectDeleted = nil
	s.hostNames = nil
}

func (s *localHostDocStore) ChatHostBinding(projectID string) (string, string) {
	s.mu.Lock()
	if b, ok := s.chatBindings[projectID]; ok {
		s.mu.Unlock()
		return b.hostID, b.name
	}
	s.mu.Unlock()
	var result struct {
		HostID string `json:"host_id"`
		Name   string `json:"name"`
	}
	if err := s.call("chat.doc_host_binding", map[string]any{"project_id": projectID}, &result); err != nil {
		s.logReadError("chat.doc_host_binding", err)
		return "", ""
	}
	s.mu.Lock()
	if s.chatBindings == nil {
		s.chatBindings = make(map[string]localHostBinding)
	}
	s.chatBindings[projectID] = localHostBinding{hostID: result.HostID, name: result.Name}
	s.mu.Unlock()
	return result.HostID, result.Name
}

func (s *localHostDocStore) ProjectHostBinding(projectID string) string {
	s.mu.Lock()
	if id, ok := s.projectBindings[projectID]; ok {
		s.mu.Unlock()
		return id
	}
	s.mu.Unlock()
	var result struct {
		HostID string `json:"host_id"`
	}
	if err := s.call("project.doc_host_binding", map[string]any{"project_id": projectID}, &result); err != nil {
		s.logReadError("project.doc_host_binding", err)
		return ""
	}
	s.mu.Lock()
	if s.projectBindings == nil {
		s.projectBindings = make(map[string]string)
	}
	s.projectBindings[projectID] = result.HostID
	s.mu.Unlock()
	return result.HostID
}

func (s *localHostDocStore) ProjectDeleted(projectID string) bool {
	s.mu.Lock()
	if d, ok := s.projectDeleted[projectID]; ok {
		s.mu.Unlock()
		return d
	}
	s.mu.Unlock()
	var result struct {
		Deleted bool `json:"deleted"`
	}
	if err := s.call("project.doc_deleted", map[string]any{"project_id": projectID}, &result); err != nil {
		s.logReadError("project.doc_deleted", err)
		return false
	}
	s.mu.Lock()
	if s.projectDeleted == nil {
		s.projectDeleted = make(map[string]bool)
	}
	s.projectDeleted[projectID] = result.Deleted
	s.mu.Unlock()
	return result.Deleted
}

func (s *localHostDocStore) HostName(hostID string) string {
	if strings.TrimSpace(hostID) == "" || strings.TrimSpace(hostID) == s.DeviceID() {
		return ""
	}
	s.mu.Lock()
	if name, ok := s.hostNames[hostID]; ok {
		s.mu.Unlock()
		return name
	}
	s.mu.Unlock()
	var result struct {
		Name string `json:"name"`
	}
	if err := s.call("host.doc_name", map[string]any{"host_id": hostID}, &result); err != nil {
		s.logReadError("host.doc_name", err)
		return ""
	}
	s.mu.Lock()
	if s.hostNames == nil {
		s.hostNames = make(map[string]string)
	}
	s.hostNames[hostID] = result.Name
	s.mu.Unlock()
	return result.Name
}

func (s *localHostDocStore) UpsertProject(project core.Project) error {

	wire := core.ProjectWire{Project: project, HostID: project.HostID}
	if err := s.call("chat.doc_upsert_project", map[string]any{"project": wire}, nil); err != nil {
		return err
	}
	s.clearBindingCaches()
	s.notifyDocChanged(syncWorkspaceDoc)
	return nil
}

func (s *localHostDocStore) CreateChatRow(chat core.Chat) error {
	if err := s.call("chat.doc_create_row", map[string]any{"chat": chat}, nil); err != nil {
		return err
	}
	s.notifyDocChanged(syncWorkspaceDoc)
	return nil
}

func (s *localHostDocStore) RemoveChat(id string) error {
	if err := s.call("chat.doc_delete", map[string]any{"chat_id": id}, nil); err != nil {
		return err
	}
	s.notifyDocChanged(syncWorkspaceDoc)
	return nil
}

func (s *localHostDocStore) RebindChatHost(chatID, hostID string) error {
	if err := s.call("chat.doc_rebind_chat", map[string]any{"chat_id": chatID, "host_id": hostID}, nil); err != nil {
		return err
	}
	s.notifyDocChanged(syncWorkspaceDoc)
	return nil
}

func (s *localHostDocStore) RebindProjectHost(projectID, hostID string) ([]string, error) {
	var result struct {
		Moved []string `json:"moved"`
	}
	if err := s.call("chat.doc_rebind_project", map[string]any{"project_id": projectID, "host_id": hostID}, &result); err != nil {
		return nil, err
	}
	s.clearBindingCaches()
	s.notifyDocChanged(syncWorkspaceDoc)
	return result.Moved, nil
}

func (s *localHostDocStore) AppendChatItem(chatID string, item core.ChatItem) (string, error) {
	var result struct {
		DocID string `json:"doc_id"`
	}
	item = localHostDocAppendItem(item)
	if err := s.uploadInlineBlobs(item); err != nil {
		return "", err
	}
	params := map[string]any{"chat_id": chatID, "item": item}
	if err := s.call("chat.doc_append", params, &result); err != nil {
		return "", err
	}
	s.notifyDocChanged("chat-" + chatID)
	return result.DocID, nil
}

// uploadInlineBlobs pushes any inline image/attachment payloads to the host
// blob store in chunks and clears the inline Data, so chat.doc_append only
// carries blob references. Inline data larger than ~768 KiB would exceed the
// 1 MiB RPC frame limit and make the append fail deterministically.
func (s *localHostDocStore) uploadInlineBlobs(item core.ChatItem) error {
	if s == nil || s.caller == nil {
		return errRemoteChatOffline
	}
	for i := range item.Images {
		image := &item.Images[i]
		if len(image.Data) == 0 {
			continue
		}
		id := core.ChatBlobID(*image, i)
		if err := s.caller.PutBlob(context.Background(), id, image.Data); err != nil {
			return fmt.Errorf("localhostdoc: upload image %s: %w", image.Name, err)
		}
		image.BlobID = id
		image.Data = nil
	}
	for i := range item.Attachments {
		attachment := &item.Attachments[i]
		if len(attachment.Data) == 0 {
			continue
		}
		id := attachment.BlobID
		if id == "" {
			id = blobstore.ID(attachment.Data)
		}
		if err := s.caller.PutBlob(context.Background(), id, attachment.Data); err != nil {
			return fmt.Errorf("localhostdoc: upload attachment %s: %w", attachment.Name, err)
		}
		attachment.BlobID = id
		if attachment.Size == 0 {
			attachment.Size = int64(len(attachment.Data))
		}
		attachment.Data = nil
	}
	return nil
}

func (s *localHostDocStore) SetChatItemText(chatID, docID, text string) error {
	if err := s.call("chat.doc_set_text", map[string]any{"chat_id": chatID, "item_id": docID, "text": text}, nil); err != nil {
		return err
	}
	s.notifyDocChanged("chat-" + chatID)
	return nil
}

func (s *localHostDocStore) SetChatItemFields(chatID, docID string, fields map[string]any) error {
	if err := s.call("chat.doc_set_fields", map[string]any{"chat_id": chatID, "item_id": docID, "fields": fields}, nil); err != nil {
		return err
	}
	s.notifyDocChanged("chat-" + chatID)
	return nil
}

func (s *localHostDocStore) RetryChatItem(chatID, docID string) (int, error) {
	var result struct {
		Attempt int `json:"attempt"`
	}
	if err := s.call("chat.doc_retry", map[string]any{"chat_id": chatID, "item_id": docID}, &result); err != nil {
		return 0, err
	}
	if result.Attempt > 0 {
		s.notifyDocChanged("chat-" + chatID)
	}
	return result.Attempt, nil
}

func (s *localHostDocStore) SetChatItemExec(string, string, string, int, string) error {
	return errLocalHostDocUnsupported
}

func localHostDocAppendItem(item core.ChatItem) core.ChatItem {
	out := item
	out.QuestionDraft = core.ChatQuestionDraft{}
	if item.Images != nil {
		out.Images = make([]core.ChatImage, len(item.Images))
		for i, image := range item.Images {
			image.Source = nil
			out.Images[i] = image
		}
	}
	if item.Attachments != nil {
		out.Attachments = append([]core.ChatAttachment(nil), item.Attachments...)
	}
	return out
}

func isUnsupportedDocMethodError(err error) bool {
	var protocolErr *remote.ProtocolError
	if !errors.As(err, &protocolErr) {
		return false
	}
	return protocolErr.Code == "unsupported" ||
		(protocolErr.Code == "bad_request" && strings.Contains(protocolErr.Message, "unknown method"))
}

func (s *localHostDocStore) LoadChatItemsPage(chatID string, beforeIndex, limit int) (core.ChatItemsPage, error) {
	if strings.TrimSpace(chatID) == "" {
		return core.ChatItemsPage{Items: []core.ChatItem{}}, nil
	}
	var page core.ChatItemsPage
	params := map[string]any{"chat_id": chatID, "before_index": beforeIndex}
	if limit > 0 {
		params["limit"] = limit
	}
	err := s.call("chat.doc_items_page", params, &page)
	if err != nil {
		if core.IsNotFound(err) || isRemoteUnknownChatError(err) {
			return core.ChatItemsPage{Items: []core.ChatItem{}}, nil
		}
		if isUnsupportedDocMethodError(err) {
			items, legacyErr := s.loadChatItemsViaDocGet(chatID)
			if legacyErr != nil {
				return core.ChatItemsPage{}, legacyErr
			}
			return localstore.SliceChatItemsPage(items, beforeIndex, limit), nil
		}
		return core.ChatItemsPage{}, err
	}
	if page.Items == nil {
		page.Items = []core.ChatItem{}
	}
	return page, nil
}

func (s *localHostDocStore) SearchChatItemsInChat(chatID, query string, limit int) ([]core.ChatInThreadMatch, error) {
	if strings.TrimSpace(chatID) == "" || strings.TrimSpace(query) == "" {
		return []core.ChatInThreadMatch{}, nil
	}
	var result struct {
		Matches []core.ChatInThreadMatch `json:"matches"`
	}
	params := map[string]any{"chat_id": chatID, "query": query}
	if limit > 0 {
		params["limit"] = limit
	}
	if err := s.call("chat.doc_search", params, &result); err != nil {
		if core.IsNotFound(err) || isRemoteUnknownChatError(err) || isUnsupportedDocMethodError(err) {
			return []core.ChatInThreadMatch{}, nil
		}
		return nil, err
	}
	if result.Matches == nil {
		return []core.ChatInThreadMatch{}, nil
	}
	return result.Matches, nil
}

func (s *localHostDocStore) ChatTurnSummaries(chatID string) ([]core.ChatTurnSummary, error) {
	if strings.TrimSpace(chatID) == "" {
		return []core.ChatTurnSummary{}, nil
	}
	var result struct {
		Turns []core.ChatTurnSummary `json:"turns"`
	}
	if err := s.call("chat.doc_turns", map[string]any{"chat_id": chatID}, &result); err != nil {
		if core.IsNotFound(err) || isRemoteUnknownChatError(err) || isUnsupportedDocMethodError(err) {
			return []core.ChatTurnSummary{}, nil
		}
		return nil, err
	}
	if result.Turns == nil {
		return []core.ChatTurnSummary{}, nil
	}
	return result.Turns, nil
}

func (s *localHostDocStore) ChatFileChanges(chatID string) ([]core.ChatFileRef, error) {
	if strings.TrimSpace(chatID) == "" {
		return []core.ChatFileRef{}, nil
	}
	var result struct {
		Files []core.ChatFileRef `json:"files"`
	}
	if err := s.call("chat.doc_changes", map[string]any{"chat_id": chatID}, &result); err != nil {
		if core.IsNotFound(err) || isRemoteUnknownChatError(err) || isUnsupportedDocMethodError(err) {
			return []core.ChatFileRef{}, nil
		}
		return nil, err
	}
	if result.Files == nil {
		return []core.ChatFileRef{}, nil
	}
	return result.Files, nil
}

func (s *localHostDocStore) LoadChatSnapshot(chatID, snapshotID string) ([]byte, bool, error) {
	snapshotID = strings.TrimSpace(snapshotID)
	if snapshotID == "" {
		return nil, false, nil
	}
	if snapshotID == "missing" {
		return []byte{}, true, nil
	}
	// Try local-first blob.get first (works for all blob-backed snapshots, even chunked).
	if data, _, _, err := s.BlobRange(snapshotID, 0, agentChangeMaxBytes); err == nil {
		return data, true, nil
	}
	var result struct {
		Data  []byte `json:"data"`
		Found bool   `json:"found"`
	}
	if err := s.call("chat.doc_snapshot", map[string]any{"chat_id": chatID, "snapshot_id": snapshotID}, &result); err != nil {
		if core.IsNotFound(err) || isRemoteUnknownChatError(err) || isUnsupportedDocMethodError(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return result.Data, result.Found, nil
}

func (s *localHostDocStore) LoadChatItems(chatID string) ([]core.ChatItem, error) {
	if strings.TrimSpace(chatID) == "" {
		return []core.ChatItem{}, nil
	}
	page, err := s.LoadChatItemsPage(chatID, -1, 200)
	if err != nil {
		return nil, err
	}
	if !page.HasMoreBefore {
		return page.Items, nil
	}
	pages := [][]core.ChatItem{page.Items}
	before := page.StartIndex
	total := len(page.Items)
	for before > 0 {
		next, err := s.LoadChatItemsPage(chatID, before, 200)
		if err != nil {
			return nil, err
		}
		if len(next.Items) == 0 || next.StartIndex >= before {
			break
		}
		pages = append(pages, next.Items)
		total += len(next.Items)
		before = next.StartIndex
	}
	out := make([]core.ChatItem, 0, total)
	for i := len(pages) - 1; i >= 0; i-- {
		out = append(out, pages[i]...)
	}
	return out, nil
}

func (s *localHostDocStore) loadChatItemsViaDocGet(chatID string) ([]core.ChatItem, error) {
	raw, _, err := s.DocGet(context.Background(), "chat-"+chatID)
	if err != nil {
		if core.IsNotFound(err) || isRemoteUnknownChatError(err) {
			return []core.ChatItem{}, nil
		}
		return nil, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return []core.ChatItem{}, nil
	}
	var chatDoc doc.ChatDoc
	if err := json.Unmarshal(raw, &chatDoc); err != nil {
		return nil, fmt.Errorf("localhostdoc: decode chat document %s: %w", chatID, err)
	}
	return localstore.ChatItemsFromDoc(&chatDoc), nil
}

func (s *localHostDocStore) TerminalPresets() []core.TerminalPreset { return nil }

func (s *localHostDocStore) UpsertTerminalPreset(core.TerminalPreset) error {
	return errLocalHostDocUnsupported
}

func (s *localHostDocStore) DeleteTerminalPreset(string) error {
	return errLocalHostDocUnsupported
}

func (s *localHostDocStore) Assets() []core.Asset {
	var result struct {
		Assets []core.Asset `json:"assets"`
	}
	if err := s.call("asset.doc_list", map[string]any{}, &result); err != nil {
		s.logReadError("asset.doc_list", err)
		return nil
	}
	out := core.NormalizeAssets(result.Assets)
	if out == nil {
		return []core.Asset{}
	}
	return out
}

func (s *localHostDocStore) UpsertAsset(asset core.Asset) error {
	if err := s.call("asset.doc_upsert", map[string]any{"asset": asset}, nil); err != nil {
		return err
	}
	s.notifyDocChanged(syncWorkspaceDoc)
	return nil
}

func (s *localHostDocStore) DeleteAsset(id string) error {
	if err := s.call("asset.doc_delete", map[string]any{"asset_id": id}, nil); err != nil {
		return err
	}
	s.notifyDocChanged(syncWorkspaceDoc)
	return nil
}

func (s *localHostDocStore) RepairChatProjectBindings() (int, error) { return 0, nil }
func (s *localHostDocStore) RepairChatSessionHosts() (int, error)    { return 0, nil }

func (s *localHostDocStore) BlobRange(blobID string, offset, length int64) ([]byte, int64, bool, error) {
	if offset < 0 || length < 0 {
		return nil, 0, false, fmt.Errorf("localhostdoc: negative blob range offset=%d length=%d", offset, length)
	}
	var data []byte
	next := offset
	eof := false
	for {
		want := length - int64(len(data))
		max := want
		if max <= 0 {
			max = 1
		}
		if max > remote.MaxBlobGetBytes {
			max = remote.MaxBlobGetBytes
		}
		pageOffset := next
		var page remote.BlobGetResult
		if err := s.call("blob.get", map[string]any{"id": blobID, "offset": pageOffset, "max": max}, &page); err != nil {
			return nil, 0, false, err
		}
		pageData := page.Data
		if length > 0 && int64(len(pageData)) > want {
			pageData = pageData[:want]
		}
		if length > 0 {
			data = append(data, pageData...)
		}

		if page.EOF || page.Next >= pageOffset {
			next = page.Next
		} else {
			next = pageOffset + int64(len(page.Data))
		}
		eof = page.EOF
		if length <= 0 || eof || int64(len(data)) >= length {
			break
		}
		if len(pageData) == 0 {
			return nil, 0, false, fmt.Errorf("localhostdoc: blob.get made no progress for %s at %d", blobID, pageOffset)
		}
	}
	if data == nil {
		data = []byte{}
	}
	return data, next, eof, nil
}
