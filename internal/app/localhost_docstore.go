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

type localDocCaller interface {
	Call(ctx context.Context, method string, params, result any) error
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

func (s *localHostDocStore) MigrationDone() bool { return true }

func (s *localHostDocStore) SetReplicaHost(string) {}

func (s *localHostDocStore) SetActiveChatDoc(string) {}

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

func (s *localHostDocStore) DocSet(ctx context.Context, name string, value any, version uint64) (uint64, error) {
	raw, err := marshalLocalHostDocValue(name, value)
	if err != nil {
		return 0, err
	}
	var result struct {
		Version uint64 `json:"version"`
	}

	if err := s.callCtx(ctx, "docs.set", map[string]any{"name": name, "value": raw, "version": version}, &result); err != nil {
		return 0, err
	}
	s.clearBindingCaches()
	s.notifyDocChanged(syncWorkspaceDoc)
	return result.Version, nil
}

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
	return out
}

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

func (s *localHostDocStore) TerminalPresets() []core.TerminalPreset { return nil }

func (s *localHostDocStore) UpsertTerminalPreset(core.TerminalPreset) error {
	return errLocalHostDocUnsupported
}

func (s *localHostDocStore) DeleteTerminalPreset(string) error {
	return errLocalHostDocUnsupported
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
