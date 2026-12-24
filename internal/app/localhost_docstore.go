package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"jijm/internal/core"
	"jijm/internal/remote"
)

// localHostDocStore is the desktop GUI's document store after the
// 2026-12-24 §7/§11 step-1 switch: a.localDocs no longer is the projection
// cache, it is a proxy to the document library the local host process
// already owns. Reads ride chat.mirror (full history) and the doc list
// RPCs; writes ride the chat.doc_* RPCs. The projection store survives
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
type localHostDocStore struct {
	caller   chatMirrorCaller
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
	// change a binding). A cold miss still costs one RPC.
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

func newLocalHostDocStore(caller chatMirrorCaller, endpoint remote.LocalEndpoint, cacheDir string) *localHostDocStore {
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

// DeviceID returns the local host's id. In the document model this
// machine's device id and its host id are the same value (the host owns
// the only local document library), so endpoint.HostID is the device id
// here — unlike the projection cache's generated client id, which was
// only the GUI install's own label.
func (s *localHostDocStore) DeviceID() string { return s.endpoint.HostID }

func (s *localHostDocStore) WorkspaceID() string { return s.endpoint.WorkspaceID }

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
	if strings.TrimSpace(hostID) == "" || strings.TrimSpace(hostID) == s.endpoint.HostID {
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
func (s *localHostDocStore) SetChatItemExec(string, string, string, string, int, string) error {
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

// --- history read: chat.mirror ---

// LoadChatItems pages the full history through chat.mirror. An unknown
// chat answers an empty slice and no error: localstore.LoadChatItems on
// a missing document returns an empty document's rows, and a
// mirror-missing chat must not scare the reader with a failure notice.
// Any real page error discards every page (fetchChatMirrorHistory).
func (s *localHostDocStore) LoadChatItems(chatID string) ([]core.ChatItem, error) {
	items, _, missing, err := fetchChatMirrorHistory(s.caller, chatID)
	if missing {
		return []core.ChatItem{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]core.ChatItem, 0, len(items))
	for _, item := range items {
		out = append(out, mirrorChatItemToCore(item))
	}
	return out, nil
}

// mirrorChatItemToCore converts one chat.mirror wire item back to a
// document row. It mirrors remoteChatLink.remoteRow field for field,
// except the row id: a mirror item's wire id IS its document id
// (projectChatItem puts DocID on the wire), so DocID is that id for
// 16-hex rows and ID stays the wire id — no remote: or doc: row prefix
// is minted here. Known consequence, recorded in RESULT.md: consumers
// that recognise replayed document rows by the doc: prefix
// (hasHistoryRows, mergeDocRefreshRows' live-row preference) treat these
// rows as live rows, so a later refresh merges the in-memory copy
// instead of replacing it wholesale.
func mirrorChatItemToCore(item remote.ChatItem) core.ChatItem {
	row := core.ChatItem{
		ID: item.ID, ReplyTo: item.ReplyTo, Kind: core.ChatKind(item.Kind),
		Text: item.Text, RunID: item.RunID,
		ToolName: item.ToolName, ToolDetail: item.ToolDetail, ToolSummary: item.ToolSummary,
		ToolInput: normalizeChatToolInput(item.ToolInput),
		Files:     chatFileRefsFromRemote(item.Files),
		ToolDone:  item.ToolDone, ToolOK: item.ToolOK, ToolUnknown: item.ToolUnknown,
		PermissionID: item.PermissionID, PermissionState: item.PermissionState,
		PermissionNote: item.PermissionNote, PermissionError: item.PermissionError,
		ExecState: item.ExecState, ExecAttempt: item.ExecAttempt, ExecError: item.ExecError,
		Questions:       remoteChatQuestionsForApp(item.Questions),
		QuestionAnswers: remoteChatAnswersCopy(item.QuestionAnswers),
		IsErr:           item.IsErr,
	}
	if isLocalHexID(item.ID) {
		row.DocID = item.ID
	}
	if row.Kind == core.ChatUser {
		for _, ref := range item.Images {
			row.Images = append(row.Images, core.ChatImage{
				Name: ref.Name, MediaType: ref.MediaType, Placeholder: true,
			})
		}
		for _, ref := range item.Attachments {
			row.Attachments = append(row.Attachments, core.ChatAttachment{
				BlobID: ref.BlobID, Name: ref.Name, MediaType: ref.MediaType,
				Size: ref.Size, Placeholder: true,
			})
		}
	}
	if len(row.Questions) > 0 {
		row.QuestionDraft = newChatQuestionDraft(row.Questions)
	}
	return row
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
