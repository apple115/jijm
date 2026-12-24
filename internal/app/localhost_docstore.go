package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/model"
	"jijm/internal/remote"
)

// localHostDocStore is the desktop GUI's document store after the
// 2026-12-24 §7/§11 step-1 switch: a.localDocs no longer is the projection
// cache, it is a proxy to the document library the local host process
// already owns. Reads ride docs.get (full chat documents for history)
// and the doc list RPCs; writes ride the chat.doc_* RPCs. The
// projection store survives
// beside it (a.projection) as the staging layer for the outbox, the
// pending host-write queues and mirror/live rows landed on disk — it is
// no longer the source for chat/project lists or history.
//
// Concurrency premise: every RPC here is synchronous, so these methods
// must only run on the existing asynchronous paths that already called
// the document service off the UI thread (load/save goroutines in
// loadChats/fetchChats, saveChats, persistChatItem from send/retry
// actions, and the background refresh/replay reads). They must never be
// called from a UI-thread draw path: a 10s timeout there would freeze
// the window. A few no-error accessors (ChatHostBinding, HostName, ...)
// have legacy UI-thread callers with synchronous signatures; those RPCs
// go to the local host over its link and normally answer in
// milliseconds, but they remain the known rough edge of this step (see
// RESULT.md). New code must not add UI-thread callers.
// localDocCaller is the slice of a chat link the proxy needs: one RPC
// round trip, resolved per Call by lazyLocalHostDocCaller.
type localDocCaller interface {
	Call(ctx context.Context, method string, params, result any) error
}

type localHostDocStore struct {
	caller   localDocCaller
	endpoint remote.LocalEndpoint
	// cacheDir is the GUI cache directory (where projection.db lives),
	// NOT the host's document directory: Dir() reports where this
	// process's staging cache lives, and the GUI never reads the host
	// document files directly (§7: the host process keeps its lock).
	cacheDir string

	mu             sync.Mutex
	docChangeHook  func(string)
	blobStoredHook func(string)
	writeErrorHook func(error)
	blobPruneLogf  func(string, ...any)

	// Binding caches for the no-error accessors (ChatHostBinding,
	// ProjectHostBinding, ProjectDeleted, HostName): legacy draw-path
	// callers invoke them synchronously per frame, so an RPC per call
	// would freeze the window on a slow link. Successful answers are
	// cached per id and served without an RPC; the caches clear on
	// DocSet / UpsertProject / RebindProjectHost (the writes that can
	// change a binding) and on InvalidateBindingCaches, which the
	// docs.changed path calls when a change arrives from elsewhere.
	// A cold miss still costs one RPC.
	chatBindings    map[string]localHostBinding
	projectBindings map[string]string
	projectDeleted  map[string]bool
	hostNames       map[string]string
}

var _ localDocsAPI = (*localHostDocStore)(nil)

// errLocalHostDocUnsupported marks interface methods the local host doc
// RPC contract does not cover yet. They fail loudly instead of pretending
// a write landed.
var errLocalHostDocUnsupported = errors.New("localhostdoc: operation not supported by the local host doc channel")

const localHostDocTimeout = 10 * time.Second

func newLocalHostDocStore(caller localDocCaller, endpoint remote.LocalEndpoint, cacheDir string) *localHostDocStore {
	endpoint.HostID = strings.TrimSpace(endpoint.HostID)
	endpoint.WorkspaceID = strings.TrimSpace(endpoint.WorkspaceID)
	return &localHostDocStore{caller: caller, endpoint: endpoint, cacheDir: cacheDir}
}

// lazyLocalHostDocCaller resolves the local host link on every Call: at
// opener time the link usually does not exist yet, and afterwards it is
// replaced on every reconnect. A missing link surfaces as
// errRemoteChatOffline, exactly like a remoteChatLink.Call on a dead
// link, so load/save callers keep their existing failure paths.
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

// loadLocalHostDocsOnOpen re-reads the chat/project lists when the local
// host link comes online and this app's document store is the proxy. At
// startup finishStart already called loadChats/loadProjects, but with
// the link offline those reads failed (chatsLoaded/projectsLoaded stayed
// false); without this trigger the lists would only fill at the next
// 30s reconcile. It runs on the UI thread via postOpen's submit, and
// loadChats/loadProjects themselves only spawn the background reads.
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
}

// --- identity / lifecycle (no RPC: routing itself reads these) ---

// effectiveEndpoint is the endpoint identity this proxy routes to. A
// proxy opened before the endpoint file existed carries an empty
// endpoint; the local-host watcher publishes the discovered endpoint
// on the App (a.localHostEndpoint) without reopening the store, so
// fall back to it until this proxy's own endpoint is set. The lazy
// caller resolves its link the same way per Call.
func (s *localHostDocStore) effectiveEndpoint() remote.LocalEndpoint {
	if s.endpoint.HostID != "" || s.endpoint.WorkspaceID != "" {
		return s.endpoint
	}
	if lazy, ok := s.caller.(lazyLocalHostDocCaller); ok && lazy.app != nil && lazy.app.localHostEndpoint != nil {
		return *lazy.app.localHostEndpoint
	}
	return s.endpoint
}

// DeviceID returns the local host's id. In the document model this
// machine's device id and its host id are the same value (the host owns
// the only local document library), so the endpoint HostID is the
// device id here — unlike the projection cache's generated client id,
// which was only the GUI install's own label. Before discovery (no
// endpoint known yet) fall back to the staging projection's id: the
// local-host watcher reads DeviceID to register the discovered host,
// and the registry refuses a local record with an empty device id —
// the pre-retirement discovery flow got this value from the
// projection service the same way.
func (s *localHostDocStore) DeviceID() string {
	if id := s.effectiveEndpoint().HostID; id != "" {
		return id
	}
	if lazy, ok := s.caller.(lazyLocalHostDocCaller); ok && lazy.app != nil && lazy.app.projection != nil {
		return lazy.app.projection.DeviceID()
	}
	return ""
}

func (s *localHostDocStore) WorkspaceID() string { return s.effectiveEndpoint().WorkspaceID }

func (s *localHostDocStore) Dir() string { return s.cacheDir }

// Close is a no-op: the link belongs to the App (closing it would kill
// the local host connection for every other panel), and the projection
// staging store is closed by the App/open paths that own it, not by the
// proxy that merely sits in front of the host.
func (s *localHostDocStore) Close() error { return nil }

// MigrationDone is true: the host document library is already in
// document form; there is no legacy migration marker on this side.
func (s *localHostDocStore) MigrationDone() bool { return true }

// SetReplicaHost is a no-op: replica routing is the local host process's
// own concern; the GUI proxy always talks to that one host.
func (s *localHostDocStore) SetReplicaHost(string) {}

// SetActiveChatDoc is a no-op: chat document residency/eviction is the
// host process's concern; the proxy holds no document cache.
func (s *localHostDocStore) SetActiveChatDoc(string) {}

// SweepOrphanBlobsAsync is a no-op: the host sweeps its own blob store.
func (s *localHostDocStore) SweepOrphanBlobsAsync(time.Duration, func(error)) {}

// --- hooks: stored; document-change invoked, the rest deliberately not ---

// SetDocumentChangeHook stores the hook; successful mutating RPCs invoke
// it with the localstore doc ids (the workspace doc and per-chat docs),
// so the App's refresh path runs exactly as it did for a local service.
// The host's own docs.changed broadcast refreshes again — idempotent.
func (s *localHostDocStore) SetDocumentChangeHook(fn func(string)) {
	s.mu.Lock()
	s.docChangeHook = fn
	s.mu.Unlock()
}

// SetBlobStoredHook stores the hook but the proxy never invokes it: blob
// bytes land in the host's store, and the GUI row already carries its
// bytes/placeholder from the live path. Stored so the setter is not lost.
func (s *localHostDocStore) SetBlobStoredHook(fn func(string)) {
	s.mu.Lock()
	s.blobStoredHook = fn
	s.mu.Unlock()
}

// SetWriteErrorHook stores the hook but the proxy never invokes it:
// every RPC error is returned synchronously to its caller, which already
// notifies; invoking this too would double-report one failure.
func (s *localHostDocStore) SetWriteErrorHook(fn func(error)) {
	s.mu.Lock()
	s.writeErrorHook = fn
	s.mu.Unlock()
}

// SetBlobPruneLogf stores the logger. The host owns blob pruning, so the
// proxy has nothing to log through it.
func (s *localHostDocStore) SetBlobPruneLogf(fn func(string, ...any)) {
	s.mu.Lock()
	s.blobPruneLogf = fn
	s.mu.Unlock()
}

// --- core.DocStore: docs.get / docs.set ---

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

func (s *localHostDocStore) DocSet(ctx context.Context, name string, value any, version uint64) (uint64, error) {
	raw, err := marshalLocalHostDocValue(name, value)
	if err != nil {
		return 0, err
	}
	var result struct {
		Version uint64 `json:"version"`
	}
	// Errors pass through untouched (including version conflicts):
	// core.IsVersionConflict already recognises a protocol error whose
	// code/message carries version/conflict, and SaveChats/SaveProjects
	// merge-retry on exactly that predicate.
	if err := s.callCtx(ctx, "docs.set", map[string]any{"name": name, "value": raw, "version": version}, &result); err != nil {
		return 0, err
	}
	s.clearBindingCaches()
	s.notifyDocChanged(syncWorkspaceDoc)
	return result.Version, nil
}

// marshalLocalHostDocValue mirrors projectionStore.DocSet's type switch:
// the two list documents arrive as their typed values, everything else
// that is already raw JSON passes through, and a mistyped list value is
// an error rather than a silent marshal of the wrong shape.
func marshalLocalHostDocValue(name string, value any) (json.RawMessage, error) {
	switch v := value.(type) {
	case core.ChatsDocValue:
		return json.Marshal(v)
	case *core.ChatsDocValue:
		if v == nil {
			return nil, fmt.Errorf("localhostdoc: %s value is nil", name)
		}
		return json.Marshal(v)
	case core.ProjectsDocValue:
		return json.Marshal(v)
	case *core.ProjectsDocValue:
		if v == nil {
			return nil, fmt.Errorf("localhostdoc: %s value is nil", name)
		}
		return json.Marshal(v)
	case json.RawMessage:
		return v, nil
	case []byte:
		return json.RawMessage(v), nil
	default:
		if name == core.ChatsDoc || name == core.ProjectsDoc {
			return nil, fmt.Errorf("localhostdoc: %s value is %T", name, value)
		}
		return json.Marshal(value)
	}
}

// --- workspace reads (synchronous, no-error signatures: nil on failure) ---

func (s *localHostDocStore) ChatList() []core.Chat {
	var result struct {
		Chats []core.Chat `json:"chats"`
	}
	if err := s.call("chat.doc_list", map[string]any{}, &result); err != nil {
		return nil
	}
	return result.Chats
}

func (s *localHostDocStore) ProjectList() []core.Project {
	var result struct {
		Projects []core.ProjectWire `json:"projects"`
	}
	if err := s.call("project.doc_list", map[string]any{}, &result); err != nil {
		return nil
	}
	out := make([]core.Project, 0, len(result.Projects))
	for _, wire := range result.Projects {
		project := wire.Project
		project.HostID = wire.HostID
		out = append(out, project)
	}
	return out
}

func (s *localHostDocStore) ChatMeta(chatID string) (core.Chat, bool) {
	var result struct {
		Chat  core.Chat `json:"chat"`
		OK    bool      `json:"ok"`
		Found bool      `json:"found"`
	}
	if err := s.call("chat.doc_meta", map[string]any{"chat_id": chatID}, &result); err != nil {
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
		return "", false
	}
	return result.Title, result.OK || result.Found
}

type localHostBinding struct {
	hostID string
	name   string
}

// InvalidateBindingCaches drops every cached binding answer. The
// docs.changed handler calls it when a document change arrives from
// another device, so the next draw-path accessor re-reads the binding
// instead of serving the stale cache.
func (s *localHostDocStore) InvalidateBindingCaches() {
	if s == nil {
		return
	}
	s.clearBindingCaches()
}

// clearBindingCaches drops every cached binding answer. Called after a
// workspace write that can change bindings (DocSet, UpsertProject,
// RebindProjectHost).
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

// --- workspace writes ---

func (s *localHostDocStore) UpsertProject(project core.Project) error {
	// ProjectWire carries host_id beside the persisted fields; sending a
	// bare core.Project would drop the binding (its HostID is json:"-").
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

// RemoveChat writes the workspace tombstone into the local host's
// document library via chat.doc_delete; sync carries it to the bound
// host like any other workspace op.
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

// --- chat item writes ---

func (s *localHostDocStore) AppendChatItem(chatID string, item core.ChatItem) (string, error) {
	var result struct {
		DocID string `json:"doc_id"`
	}
	params := map[string]any{"chat_id": chatID, "item": localHostDocAppendItem(item)}
	if err := s.call("chat.doc_append", params, &result); err != nil {
		return "", err
	}
	s.notifyDocChanged("chat-" + chatID)
	return result.DocID, nil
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

// SetChatItemExec has no doc RPC in the contract: exec state is written
// by the bound host that executes the item, never by this GUI proxy.
func (s *localHostDocStore) SetChatItemExec(string, string, string, int, string) error {
	return errLocalHostDocUnsupported
}

// localHostDocAppendItem prepares one item for chat.doc_append. The
// host decodes the item as a core.ChatItem (encoding/json field names),
// so the item travels as-is; only GUI-memory fields are cleared:
// ChatImage.Source is a ui.ImageSource this process must never marshal,
// and the question draft is in-memory selection state the document
// does not store. Blob bytes travel inline in Images/Attachments Data
// (base64 via encoding/json) so the host stores them before the row
// referencing them, exactly as localstore.AppendChatItem stores local
// bytes first; a BlobID-only entry references bytes already stored.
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
	return out
}

// --- history read: docs.get chat document ---

// LoadChatItems reads the chat document ("chat-"+chatID) through
// docs.get and converts it to rows. docs.get returns the whole
// document in one response, so a long chat costs one full-document
// transfer per load; callers window the rows for display but the
// transfer is not paged (the LoadChatItems contract is full history).
// An unknown or doc-deleted chat answers an empty slice and no error:
// the workspace tombstone is the delete truth, and a missing document
// must not scare the reader with a failure notice. Any other error
// (offline link, decode failure) propagates.
func (s *localHostDocStore) LoadChatItems(chatID string) ([]core.ChatItem, error) {
	if strings.TrimSpace(chatID) == "" {
		return []core.ChatItem{}, nil
	}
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
	return chatDocItemsToCore(&chatDoc), nil
}

// chatDocItemsToCore converts one chat document to rows, replicating
// localstore's conversion (its converter is unexported): items order
// by (HLC, author, id), and a non-user reply is grouped directly under
// the user row its reply_to names, so the thread reads turn by turn.
// Row ids take the doc: prefix localstore mints, so history-row
// recognition (hasHistoryRows, mergeDocRefreshRows) treats these rows
// as document rows, exactly like a directly opened local store.
func chatDocItemsToCore(chat *doc.ChatDoc) []core.ChatItem {
	if chat == nil {
		return nil
	}
	type entry struct {
		id   string
		item *doc.Item
	}
	entries := make([]entry, 0, len(chat.Items))
	for id, item := range chat.Items {
		entries = append(entries, entry{id: id, item: item})
	}
	sort.Slice(entries, func(i, j int) bool {
		left, right := entries[i], entries[j]
		if cmp := left.item.HLC.Compare(right.item.HLC); cmp != 0 {
			return cmp < 0
		}
		if left.item.Author != right.item.Author {
			return left.item.Author < right.item.Author
		}
		return left.id < right.id
	})
	userIDs := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if core.ChatKind(entry.item.Kind) == core.ChatUser {
			userIDs[entry.id] = struct{}{}
		}
	}
	var (
		children map[string][]core.ChatItem
		topLevel []core.ChatItem
	)
	topLevel = make([]core.ChatItem, 0, len(entries))
	for _, entry := range entries {
		row := chatDocItemToCore(entry.id, entry.item)
		if row.Kind != core.ChatUser && row.ReplyTo != "" {
			if _, ok := userIDs[row.ReplyTo]; ok {
				if children == nil {
					children = make(map[string][]core.ChatItem)
				}
				children[row.ReplyTo] = append(children[row.ReplyTo], row)
				continue
			}
		}
		topLevel = append(topLevel, row)
	}
	if len(children) == 0 {
		return topLevel
	}
	out := make([]core.ChatItem, 0, len(entries))
	for _, row := range topLevel {
		out = append(out, row)
		if row.Kind == core.ChatUser {
			if kids := children[row.DocID]; len(kids) > 0 {
				out = append(out, kids...)
			}
		}
	}
	return out
}

// chatDocItemToCore maps one document item onto a UI row, field for
// field like localstore's converter: text through core.DocItemText (an
// LWW override wins over the chunks), LWW fields through the exported
// core.DocStringField/DocBoolField, blobs as placeholders carrying
// their blob id, and a permission card still pending when its process
// stopped becomes expired.
func chatDocItemToCore(id string, item *doc.Item) core.ChatItem {
	out := core.ChatItem{
		ID:    core.DocRowPrefix + id,
		DocID: id,
		Kind:  core.ChatKind(item.Kind),
		Text:  core.DocItemText(item),
	}
	if item.CreatedMS != 0 {
		out.Time = time.UnixMilli(item.CreatedMS)
	}
	if value, ok := core.DocStringField(item, "tool_name"); ok {
		out.ToolName = value
	}
	if value, ok := core.DocStringField(item, "tool_detail"); ok {
		out.ToolDetail = value
	}
	if value, ok := core.DocStringField(item, "tool_summary"); ok {
		out.ToolSummary = value
	}
	if value, ok := core.DocBoolField(item, "tool_done"); ok {
		out.ToolDone = value
	}
	if value, ok := core.DocBoolField(item, "tool_ok"); ok {
		out.ToolOK = value
	}
	if value, ok := core.DocBoolField(item, "tool_unknown"); ok {
		out.ToolUnknown = value
	}
	if value, ok := chatDocIntField(item, "tool_end_ms"); ok && value > 0 {
		out.ToolEnd = time.UnixMilli(int64(value))
	}
	if value, ok := core.DocBoolField(item, "is_err"); ok {
		out.IsErr = value
	}
	if value, ok := core.DocStringField(item, "action"); ok {
		out.Action = value
	}
	if value, ok := core.DocBoolField(item, "undelivered"); ok {
		out.Undelivered = value
	}
	if value, ok := core.DocBoolField(item, "subagent"); ok {
		out.Subagent = value
	}
	if value, ok := core.DocStringField(item, "reply_to"); ok {
		out.ReplyTo = value
	}
	if item.Exec != nil {
		out.ExecState = item.Exec.State
		out.ExecAttempt = item.Exec.Attempt
		out.ExecError = item.Exec.Error
	}
	if value, ok := core.DocStringField(item, "permission_state"); ok {
		out.PermissionState = value
	}
	if value, ok := core.DocStringField(item, "permission_note"); ok {
		out.PermissionNote = value
	}
	if value, ok := core.DocStringField(item, "permission_error"); ok {
		out.PermissionError = value
	}
	if value, ok := chatDocIntField(item, "permission_id"); ok {
		out.PermissionID = value
	}
	out.ToolInput = chatDocRawField(item, "tool_input")
	if len(out.ToolInput) == 0 || string(out.ToolInput) == "null" {
		out.ToolInput = nil
	}
	out.Files = chatDocFilesField(item, "files")
	out.Questions = chatDocQuestionsField(item, "questions")
	out.QuestionAnswers = chatDocAnswersField(item, "question_answers")
	for _, blob := range item.Blobs {
		if strings.HasPrefix(strings.ToLower(blob.MediaType), "image/") {
			out.Images = append(out.Images, core.ChatImage{
				Name:        blob.Name,
				MediaType:   blob.MediaType,
				Placeholder: true,
				BlobID:      blob.BlobID,
			})
			continue
		}
		out.Attachments = append(out.Attachments, core.ChatAttachment{
			Name:        blob.Name,
			MediaType:   blob.MediaType,
			Size:        blob.Size,
			Placeholder: true,
			BlobID:      blob.BlobID,
		})
	}
	if out.Kind == core.ChatPermission &&
		(out.PermissionState == "" || out.PermissionState == core.PermissionPending) {
		out.PermissionState = core.PermissionExpired
	}
	return out
}

func chatDocIntField(item *doc.Item, name string) (int, bool) {
	field, ok := item.Fields[name]
	if !ok {
		return 0, false
	}
	switch value := field.Value.(type) {
	case float64:
		return int(value), true
	case int:
		return value, true
	case json.Number:
		n, err := value.Int64()
		return int(n), err == nil
	default:
		return 0, false
	}
}

func chatDocRawField(item *doc.Item, name string) json.RawMessage {
	field, ok := item.Fields[name]
	if !ok {
		return nil
	}
	// A live write stores the decoded value; a migrated transcript
	// stores the raw JSON text as a string. Both must come back as
	// JSON bytes or a migrated tool row loses its detail.
	if text, ok := field.Value.(string); ok {
		if raw := json.RawMessage(strings.TrimSpace(text)); json.Valid(raw) {
			return raw
		}
		raw, err := json.Marshal(text)
		if err != nil {
			return nil
		}
		return raw
	}
	raw, err := json.Marshal(field.Value)
	if err != nil {
		return nil
	}
	return raw
}

func chatDocFilesField(item *doc.Item, name string) []core.ChatFileRef {
	field, ok := item.Fields[name]
	if !ok {
		return nil
	}
	raw, err := json.Marshal(field.Value)
	if err != nil {
		return nil
	}
	var stored []model.ChatFileRefJSON
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil
	}
	out := make([]core.ChatFileRef, 0, len(stored))
	for _, ref := range stored {
		out = append(out, core.ChatFileRef{
			Path:           ref.Path,
			Dir:            ref.Dir,
			Line:           ref.Line,
			Tool:           ref.Tool,
			Counted:        ref.Counted,
			Added:          ref.Added,
			Deleted:        ref.Deleted,
			Patch:          ref.Patch,
			BeforeSnapshot: ref.BeforeSnapshot,
			AfterSnapshot:  ref.AfterSnapshot,
			BeforeText:     ref.BeforeText,
			AfterText:      ref.AfterText,
			Confidence:     ref.Confidence,
			Truncated:      ref.Truncated,
		})
	}
	return out
}

func chatDocQuestionsField(item *doc.Item, name string) []core.ChatQuestion {
	field, ok := item.Fields[name]
	if !ok {
		return nil
	}
	raw, err := json.Marshal(field.Value)
	if err != nil {
		return nil
	}
	var stored []model.ChatQuestion
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil
	}
	out := make([]core.ChatQuestion, 0, len(stored))
	for _, question := range stored {
		options := make([]core.ChatQuestionOption, 0, len(question.Options))
		for _, option := range question.Options {
			options = append(options, core.ChatQuestionOption{
				Label:       option.Label,
				Description: option.Description,
			})
		}
		out = append(out, core.ChatQuestion{
			Header:      question.Header,
			Question:    question.Question,
			MultiSelect: question.MultiSelect,
			Options:     options,
		})
	}
	return out
}

func chatDocAnswersField(item *doc.Item, name string) map[string]string {
	field, ok := item.Fields[name]
	if !ok {
		return nil
	}
	raw, err := json.Marshal(field.Value)
	if err != nil {
		return nil
	}
	var answers map[string]string
	if err := json.Unmarshal(raw, &answers); err != nil {
		return nil
	}
	return answers
}

// --- terminal presets / repairs: no contract RPC, safe defaults ---

// TerminalPresets has no doc RPC in the contract yet: answer empty
// rather than guessing a shape. The GUI has no preset caller on this
// path today (presets were projection/localstore state).
func (s *localHostDocStore) TerminalPresets() []core.TerminalPreset { return nil }

func (s *localHostDocStore) UpsertTerminalPreset(core.TerminalPreset) error {
	return errLocalHostDocUnsupported
}

func (s *localHostDocStore) DeleteTerminalPreset(string) error {
	return errLocalHostDocUnsupported
}

// RepairChatProjectBindings / RepairChatSessionHosts operate on a
// local workspace projection; the host document library has no such
// repair surface through this channel. Match projectionStore: 0, nil.
func (s *localHostDocStore) RepairChatProjectBindings() (int, error) { return 0, nil }
func (s *localHostDocStore) RepairChatSessionHosts() (int, error)    { return 0, nil }

// --- blobs: blob.get paging ---

// BlobRange accumulates blob.get pages up to length, mirroring
// blobstore.GetRange semantics: data from offset, next is the offset
// after the last byte returned (the blob size when past the end), and
// eof reports the blob ended at or before next. A zero length probes
// one byte to learn eof/next without returning data.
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
		// Trust Next, except a non-EOF page that fails to advance: past
		// the end the backend reports Next==size (< offset), which is
		// exactly GetRange's past-end next, so EOF pages keep it.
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
