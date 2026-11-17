package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"jijm/internal/blobstore"
	"jijm/internal/doc"
)

// docRowPrefix marks a conversation row that came from a chat document. It
// is distinct from the live id prefixes (msg:, as:, tool:, notice:) and from
// the transcript replay prefix (hist:), so the three sources never collide.
const docRowPrefix = "doc:"

// newDocItemID is the 16-hex id of one item in a chat document.
func newDocItemID() string { return newLocalHexID() }

// LoadChatItems rebuilds the conversation from one chat document. Items are
// ordered by (HLC, author, id), the document's own event order. It never
// reads a transcript.
func (s *localDocsService) LoadChatItems(chatID string) ([]ChatItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errLocalDocsClosed
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return nil, err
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
	out := make([]ChatItem, 0, len(entries))
	for _, entry := range entries {
		out = append(out, chatItemFromDoc(entry.id, entry.item))
	}
	return out, nil
}

// chatItemFromDoc maps one document item onto the UI row. A permission card
// that was still pending when the process stopped becomes expired: only the
// live sidecar generation could have accepted the answer.
func chatItemFromDoc(id string, item *doc.Item) ChatItem {
	out := ChatItem{
		ID:    docRowPrefix + id,
		DocID: id,
		Kind:  ChatKind(item.Kind),
		Text:  docItemText(item),
	}
	if item.CreatedMS != 0 {
		out.Time = time.UnixMilli(item.CreatedMS)
	}
	if value, ok := docStringField(item, "tool_name"); ok {
		out.ToolName = value
	}
	if value, ok := docStringField(item, "tool_detail"); ok {
		out.ToolDetail = value
	}
	if value, ok := docStringField(item, "tool_summary"); ok {
		out.ToolSummary = value
	}
	if value, ok := docBoolField(item, "tool_done"); ok {
		out.ToolDone = value
	}
	if value, ok := docBoolField(item, "tool_ok"); ok {
		out.ToolOK = value
	}
	if value, ok := docBoolField(item, "tool_unknown"); ok {
		out.ToolUnknown = value
	}
	if value, ok := docIntField(item, "tool_end_ms"); ok && value > 0 {
		out.ToolEnd = time.UnixMilli(int64(value))
	}
	if value, ok := docBoolField(item, "is_err"); ok {
		out.IsErr = value
	}
	if value, ok := docStringField(item, "action"); ok {
		out.Action = value
	}
	if value, ok := docBoolField(item, "undelivered"); ok {
		out.Undelivered = value
	}
	if value, ok := docBoolField(item, "subagent"); ok {
		out.Subagent = value
	}
	if item.Exec != nil {
		out.ExecState = item.Exec.State
		out.ExecAttempt = item.Exec.Attempt
		out.ExecError = item.Exec.Error
	}
	if value, ok := docStringField(item, "permission_state"); ok {
		out.PermissionState = value
	}
	if value, ok := docStringField(item, "permission_note"); ok {
		out.PermissionNote = value
	}
	if value, ok := docStringField(item, "permission_error"); ok {
		out.PermissionError = value
	}
	if value, ok := docIntField(item, "permission_id"); ok {
		out.PermissionID = value
	}
	out.ToolInput = docRawField(item, "tool_input")
	out.Files = docFilesField(item, "files")
	if out.Kind == ChatTool {
		// A migrated tool row stores only the transcript's raw input; the
		// detail line and file chips are recomputed from it exactly as the
		// live path derived them.
		if out.ToolDetail == "" && len(out.ToolInput) > 0 {
			out.ToolDetail = toolCommand(out.ToolName, out.ToolInput)
		}
		if len(out.Files) == 0 && len(out.ToolInput) > 0 {
			out.Files = chatToolFiles(out.ToolName, out.ToolInput)
		}
	}
	if len(out.Files) == 0 && out.Kind == ChatAssistant {
		// Assistant file chips derive from the text; a document written
		// before the files field existed still gets them.
		out.Files = chatTextFiles(out.Text)
	}
	out.Questions = docQuestionsField(item, "questions")
	out.QuestionAnswers = docAnswersField(item, "question_answers")
	for _, blob := range item.Blobs {
		out.Images = append(out.Images, ChatImage{
			Name:        blob.Name,
			MediaType:   blob.MediaType,
			Placeholder: true,
			BlobID:      blob.BlobID,
		})
	}
	if out.Kind == ChatPermission &&
		(out.PermissionState == "" || out.PermissionState == permissionPending) {
		out.PermissionState = permissionExpired
	}
	return out
}

// AppendChatItem writes one new row and its text, blobs and fields. The
// returned id is the document item id; item.DocID is reused when set.
func (s *localDocsService) AppendChatItem(chatID string, item ChatItem) (string, error) {
	s.mu.Lock()
	docID, stored, err := s.appendChatItemLocked(chatID, item)
	s.mu.Unlock()
	if err == nil && stored {
		// The bytes may complete an item the executor left in waiting_blob.
		// Append stores pictures before any document op, so the rescan runs
		// after the row that carries them is durable.
		s.docChanged("chat-" + chatID)
	}
	return docID, err
}

// appendChatItemLocked is AppendChatItem under the service lock. stored
// reports that picture bytes were written to the blob store.
func (s *localDocsService) appendChatItemLocked(chatID string, item ChatItem) (string, bool, error) {
	if s.closed {
		return "", false, errLocalDocsClosed
	}
	docID := item.DocID
	if docID == "" {
		docID = newDocItemID()
	}
	// Store the bytes before any document op: a row must never reference a
	// picture this machine cannot produce. A full disk therefore rejects the
	// whole row instead of silently dropping the attachment.
	blobIDs := make([]string, len(item.Images))
	storedBytes := false
	for i, image := range item.Images {
		blobIDs[i] = chatBlobID(image, i)
		if len(image.Data) == 0 || s.blobs == nil {
			continue
		}
		stored, err := s.blobs.Put(image.Data)
		if err != nil {
			return "", storedBytes, err
		}
		blobIDs[i] = stored
		storedBytes = true
	}
	createdMS := item.Time.UnixMilli()
	if item.Time.IsZero() {
		createdMS = time.Now().UnixMilli()
	}
	if err := s.appendChatOpLocked(chatID, "item.add", chatItemAdd{
		ID:        docID,
		Kind:      string(item.Kind),
		Author:    s.deviceID,
		CreatedMS: createdMS,
	}); err != nil {
		return docID, storedBytes, err
	}
	if item.Text != "" {
		if err := s.appendChatOpLocked(chatID, "item.text", chatTextChunk{
			ID:     docID,
			Device: s.deviceID,
			Seq:    1,
			Text:   item.Text,
		}); err != nil {
			return docID, storedBytes, err
		}
	}
	for i, image := range item.Images {
		if err := s.appendChatOpLocked(chatID, "item.blob", chatBlobPayload{
			ID:        docID,
			BlobID:    blobIDs[i],
			Name:      image.Name,
			MediaType: image.MediaType,
		}); err != nil {
			return docID, storedBytes, err
		}
	}
	if fields := chatItemDocFields(item); len(fields) > 0 {
		if err := s.appendChatItemFieldsLocked(chatID, docID, fields); err != nil {
			return docID, storedBytes, err
		}
	}
	return docID, storedBytes, nil
}

// Blob returns the durable bytes of one picture this machine stores for a
// chat row. The document holds only the content address; the bytes live in
// the blob store next to it.
func (s *localDocsService) Blob(blobID string) ([]byte, error) {
	s.mu.Lock()
	blobs := s.blobs
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return nil, errLocalDocsClosed
	}
	if blobs == nil {
		return nil, blobstore.ErrNotFound
	}
	return blobs.Get(blobID)
}

// SetChatItemText updates one item's text. A growing text appends only the
// suffix chunk; any other change writes the full text as the LWW
// text_override field, so a rewritten assistant block is not duplicated.
func (s *localDocsService) SetChatItemText(chatID, itemID, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errLocalDocsClosed
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return err
	}
	item := chat.Items[itemID]
	if item == nil {
		return fmt.Errorf("app: chat %s item %s not found", chatID, itemID)
	}
	current := docItemText(item)
	if text == current {
		return nil
	}
	_, overridden := item.Fields["text_override"]
	if !overridden && strings.HasPrefix(text, current) {
		if suffix := text[len(current):]; suffix != "" {
			return s.appendChatOpLocked(chatID, "item.text", chatTextChunk{
				ID:     itemID,
				Device: s.deviceID,
				Seq:    nextChatTextSeq(item, s.deviceID),
				Text:   suffix,
			})
		}
	}
	return s.appendChatOpLocked(chatID, "item.field", chatFieldPayload{
		ID:    itemID,
		Field: "text_override",
		Value: text,
	})
}

// SetChatItemFields updates several LWW fields in one batch: one lock and
// one goroutine-free call, not one write per field.
func (s *localDocsService) SetChatItemFields(chatID, itemID string, fields map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errLocalDocsClosed
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return err
	}
	if chat.Items[itemID] == nil {
		return fmt.Errorf("app: chat %s item %s not found", chatID, itemID)
	}
	return s.appendChatItemFieldsLocked(chatID, itemID, fields)
}

// chatExecPayload is the item.exec payload the document core decodes.
type chatExecPayload struct {
	ItemID  string `json:"item_id"`
	State   string `json:"state"`
	HostID  string `json:"host_id,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
	Error   string `json:"error,omitempty"`
}

// chatRetryPayload is the item.retry payload the document core decodes.
type chatRetryPayload struct {
	ItemID  string `json:"item_id"`
	Attempt int    `json:"attempt"`
}

// SetChatItemExec writes the host-owned execution state of one item. This
// desktop is the bound host for its chats, so it is the only writer of
// item.exec; the phone projects the state onto the row.
func (s *localDocsService) SetChatItemExec(chatID, itemID, state, hostID string, attempt int, errText string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errLocalDocsClosed
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return err
	}
	if chat.Items[itemID] == nil {
		return fmt.Errorf("app: chat %s item %s not found", chatID, itemID)
	}
	return s.appendChatOpLocked(chatID, "item.exec", chatExecPayload{
		ItemID: itemID, State: state, HostID: hostID, Attempt: attempt, Error: errText,
	})
}

// RetryChatItem writes an explicit item.retry for one person's row, which is
// the only way a failed or interrupted turn becomes runnable again (spec 9).
// A client and the bound host may both write it (spec 7.6); the op carries the
// next attempt so the host can tell a retry from a replay. The returned attempt
// is zero when nothing was written: the row is missing, is not one person's
// message, or is not in a terminal failure, so a double click or a stale row
// cannot queue a second turn for the same item.
func (s *localDocsService) RetryChatItem(chatID, itemID string) (int, error) {
	s.mu.Lock()
	attempt, wrote, err := s.retryChatItemLocked(chatID, itemID)
	s.mu.Unlock()
	if err == nil && wrote {
		// The op is the trigger: the bound host consumes it on its next
		// session, and this device's projections catch up at the same time.
		s.docChanged("chat-" + chatID)
	}
	return attempt, err
}

// retryChatItemLocked is RetryChatItem under the service lock.
func (s *localDocsService) retryChatItemLocked(chatID, itemID string) (attempt int, wrote bool, err error) {
	if s.closed {
		return 0, false, errLocalDocsClosed
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return 0, false, err
	}
	item := chat.Items[itemID]
	if item == nil || item.Kind != "user" {
		return 0, false, fmt.Errorf("app: chat %s item %s not found", chatID, itemID)
	}
	if item.Exec == nil {
		return 0, false, nil
	}
	switch item.Exec.State {
	case "error", "interrupted":
	default:
		// queued, waiting_blob, running and done are already in the host's
		// hands; a retry there would duplicate work.
		return 0, false, nil
	}
	attempt = item.Exec.Attempt + 1
	if attempt < 1 {
		attempt = 1
	}
	if err := s.appendChatOpLocked(chatID, "item.retry", chatRetryPayload{
		ItemID: itemID, Attempt: attempt,
	}); err != nil {
		return 0, false, err
	}
	return attempt, true, nil
}

// MarkRunningItemsInterrupted turns every running item into interrupted at
// startup: the sidecar generation that owned it is gone, and the person must
// press retry instead of the host silently running it twice (spec 9). It is
// the recovery half of the startup scan.
func (s *localDocsService) MarkRunningItemsInterrupted() error {
	_, err := s.StartupChatExecScan()
	return err
}

// ChatItemExec reports whether a chat document holds an item and its exec
// state ("" when it was never queued).
func (s *localDocsService) ChatItemExec(chatID, itemID string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", false, errLocalDocsClosed
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return "", false, err
	}
	item := chat.Items[itemID]
	if item == nil {
		return "", false, nil
	}
	if item.Exec == nil {
		return "", true, nil
	}
	return item.Exec.State, true, nil
}

func (s *localDocsService) appendChatItemFieldsLocked(chatID, itemID string, fields map[string]any) error {
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := s.appendChatOpLocked(chatID, "item.field", chatFieldPayload{
			ID:    itemID,
			Field: key,
			Value: fields[key],
		}); err != nil {
			return err
		}
	}
	return nil
}

// appendChatOpLocked builds, logs and applies one chat op.
func (s *localDocsService) appendChatOpLocked(chatID, typ string, payload any) error {
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return err
	}
	seq := chat.VV[s.deviceID] + 1
	op, err := doc.NewOp("chat-"+chatID, s.deviceID, seq, s.nextHLC(), typ, payload)
	if err != nil {
		return err
	}
	if err := s.store.AppendChatOp(chatID, op); err != nil {
		return fmt.Errorf("app: append chat %s op: %w", chatID, err)
	}
	if err := chat.Apply(op); err != nil {
		return fmt.Errorf("app: apply chat %s op: %w", chatID, err)
	}
	s.noteChatOpLocked(chatID, op)
	s.maybeCompactChatLocked(chatID)
	switch typ {
	case "item.exec", "item.retry":
		// The blob wait index is derived from exec state; keep it in step
		// while the document is resident (design 5.5).
		s.reindexChatBlobWaitsLocked(chatID)
	}
	return nil
}

// chatItemDocFields is the initial LWW field set of one row. Zero values are
// omitted; a field that later changes is written explicitly by its update
// path.
func chatItemDocFields(item ChatItem) map[string]any {
	fields := make(map[string]any)
	switch item.Kind {
	case ChatTool:
		if item.ToolName != "" {
			fields["tool_name"] = item.ToolName
		}
		if item.ToolDetail != "" {
			fields["tool_detail"] = item.ToolDetail
		}
		if len(item.ToolInput) > 0 {
			fields["tool_input"] = json.RawMessage(item.ToolInput)
		}
		if item.ToolSummary != "" {
			fields["tool_summary"] = item.ToolSummary
		}
		if item.ToolDone {
			fields["tool_done"] = true
		}
		if item.ToolOK {
			fields["tool_ok"] = true
		}
		if item.ToolUnknown {
			fields["tool_unknown"] = true
		}
		if !item.ToolEnd.IsZero() {
			fields["tool_end_ms"] = item.ToolEnd.UnixMilli()
		}
	case ChatNotice:
		if item.IsErr {
			fields["is_err"] = true
		}
		if item.Action != "" {
			fields["action"] = item.Action
		}
	case ChatPermission:
		if item.PermissionID != 0 {
			fields["permission_id"] = item.PermissionID
		}
		if item.PermissionState != "" {
			fields["permission_state"] = item.PermissionState
		}
		if item.PermissionNote != "" {
			fields["permission_note"] = item.PermissionNote
		}
		if item.PermissionError != "" {
			fields["permission_error"] = item.PermissionError
		}
		if questions := chatQuestionsForDoc(item.Questions); len(questions) > 0 {
			fields["questions"] = questions
		}
		if len(item.QuestionAnswers) > 0 {
			fields["question_answers"] = item.QuestionAnswers
		}
	}
	if files := chatFilesForDoc(item.Files); len(files) > 0 {
		fields["files"] = files
	}
	if item.Undelivered {
		fields["undelivered"] = true
	}
	if item.Subagent {
		// The row is kept; the tag tells every view it belongs to a
		// subagent's conversation.
		fields["subagent"] = true
	}
	return fields
}

// docItemText materializes an item, preferring the LWW override a rewrite
// wrote over the append-only chunks it supersedes.
func docItemText(item *doc.Item) string {
	if field, ok := item.Fields["text_override"]; ok {
		if text, ok := field.Value.(string); ok {
			return text
		}
	}
	return item.MaterializedText()
}

// nextChatTextSeq is the next per-item chunk sequence for one device.
func nextChatTextSeq(item *doc.Item, device string) uint64 {
	var max uint64
	for _, chunk := range item.Text {
		if chunk.Device == device && chunk.Seq > max {
			max = chunk.Seq
		}
	}
	return max + 1
}

// chatBlobID is the content address of one attachment. M2 stores no bytes,
// so a placeholder with no data gets an id derived from its identity in the
// message instead of an empty hash that would collapse every picture into
// one ref.
func chatBlobID(image ChatImage, index int) string {
	if len(image.Data) > 0 {
		sum := sha256.Sum256(image.Data)
		return hex.EncodeToString(sum[:])
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("placeholder\x00%s\x00%s\x00%d",
		image.Name, image.MediaType, index)))
	return hex.EncodeToString(sum[:])
}

func docStringField(item *doc.Item, name string) (string, bool) {
	field, ok := item.Fields[name]
	if !ok {
		return "", false
	}
	value, ok := field.Value.(string)
	return value, ok
}

func docBoolField(item *doc.Item, name string) (bool, bool) {
	field, ok := item.Fields[name]
	if !ok {
		return false, false
	}
	value, ok := field.Value.(bool)
	return value, ok
}

func docIntField(item *doc.Item, name string) (int, bool) {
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

func docRawField(item *doc.Item, name string) json.RawMessage {
	field, ok := item.Fields[name]
	if !ok {
		return nil
	}
	// A live write stores the decoded value; a migrated transcript stores
	// the raw JSON text as a string. Both must come back as JSON bytes or a
	// migrated tool row loses its detail and file chips.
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

func docFilesField(item *doc.Item, name string) []chatFileRef {
	field, ok := item.Fields[name]
	if !ok {
		return nil
	}
	raw, err := json.Marshal(field.Value)
	if err != nil {
		return nil
	}
	var stored []chatFileRefJSON
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil
	}
	out := make([]chatFileRef, 0, len(stored))
	for _, ref := range stored {
		out = append(out, chatFileRef{
			path:      ref.Path,
			dir:       ref.Dir,
			line:      ref.Line,
			tool:      ref.Tool,
			counted:   ref.Counted,
			added:     ref.Added,
			deleted:   ref.Deleted,
			patch:     ref.Patch,
			truncated: ref.Truncated,
		})
	}
	return out
}

func docQuestionsField(item *doc.Item, name string) []ChatQuestion {
	field, ok := item.Fields[name]
	if !ok {
		return nil
	}
	raw, err := json.Marshal(field.Value)
	if err != nil {
		return nil
	}
	var stored []chatQuestionJSON
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil
	}
	out := make([]ChatQuestion, 0, len(stored))
	for _, question := range stored {
		options := make([]ChatQuestionOption, 0, len(question.Options))
		for _, option := range question.Options {
			options = append(options, ChatQuestionOption{
				Label:       option.Label,
				Description: option.Description,
			})
		}
		out = append(out, ChatQuestion{
			Header:      question.Header,
			Question:    question.Question,
			MultiSelect: question.MultiSelect,
			Options:     options,
		})
	}
	return out
}

func docAnswersField(item *doc.Item, name string) map[string]string {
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

func chatFilesForDoc(refs []chatFileRef) []chatFileRefJSON {
	if len(refs) == 0 {
		return nil
	}
	out := make([]chatFileRefJSON, 0, len(refs))
	for _, ref := range refs {
		out = append(out, chatFileRefJSON{
			Path:      ref.path,
			Dir:       ref.dir,
			Line:      ref.line,
			Tool:      ref.tool,
			Counted:   ref.counted,
			Added:     ref.added,
			Deleted:   ref.deleted,
			Patch:     ref.patch,
			Truncated: ref.truncated,
		})
	}
	return out
}

func chatQuestionsForDoc(questions []ChatQuestion) []chatQuestionJSON {
	if len(questions) == 0 {
		return nil
	}
	out := make([]chatQuestionJSON, 0, len(questions))
	for _, question := range questions {
		options := make([]chatQuestionOptionJSON, 0, len(question.Options))
		for _, option := range question.Options {
			options = append(options, chatQuestionOptionJSON{
				Label:       option.Label,
				Description: option.Description,
			})
		}
		out = append(out, chatQuestionJSON{
			Header:      question.Header,
			Question:    question.Question,
			MultiSelect: question.MultiSelect,
			Options:     options,
		})
	}
	return out
}

// sameChatFileRefs compares two file chip lists element by element.
func sameChatFileRefs(a, b []chatFileRef) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// chatFilesFieldValue is the persisted value of a files field. An empty list
// is written explicitly so it clears chips a previous value left behind.
func chatFilesFieldValue(files []chatFileRef) []chatFileRefJSON {
	if stored := chatFilesForDoc(files); len(stored) > 0 {
		return stored
	}
	return []chatFileRefJSON{}
}

// persistChatText records a changed row text in the chat document. It is a
// no-op for a row that never reached a document (a run card, a transcript
// row, or one written while the local service was unavailable).
func (a *App) persistChatText(c *chatState, item ChatItem, text string) {
	if a.localDocs == nil || c == nil || item.DocID == "" {
		return
	}
	if err := a.localDocs.SetChatItemText(c.meta.ID, item.DocID, text); err != nil {
		a.notify("保存聊天记录失败："+err.Error(), true)
	}
}

// persistChatFields records changed LWW fields of one row in one batch, so a
// tool completion costs one document write rather than one per field.
func (a *App) persistChatFields(c *chatState, item ChatItem, fields map[string]any) {
	if a.localDocs == nil || c == nil || item.DocID == "" || len(fields) == 0 {
		return
	}
	if err := a.localDocs.SetChatItemFields(c.meta.ID, item.DocID, fields); err != nil {
		a.notify("保存聊天记录失败："+err.Error(), true)
	}
}

// chatDocRefresh is one in-flight re-read of an open chat's document. The
// generation and identity guards make a result harmless when the chat was
// switched, restarted, or rebound while the read ran.
type chatDocRefresh struct {
	chatID     string
	sessionID  string
	projectID  string
	generation int
}

// refreshChatDocProjection re-reads an open chat's document after a document
// change, so rows a peer's ops added or updated (a host's assistant reply and
// item.exec state above all) become visible without a restart. It reads off
// the UI thread, like the selection replay, and keeps the current selection
// and list anchor: rows are merged by document id, never replaced wholesale.
func (a *App) refreshChatDocProjection(chatID string) {
	if a.localDocs == nil {
		return
	}
	c := a.chatByID(chatID)
	if c == nil {
		// The chat is not in the projection; its next selection reads the
		// document anyway.
		return
	}
	if chatOwnedByTranscript(c) {
		// A transcript replay installed this conversation; document rows
		// would duplicate it and the replay already owns the chat.
		return
	}
	service := a.localDocs
	req := chatDocRefresh{
		chatID:     chatID,
		sessionID:  c.meta.SessionID,
		projectID:  c.meta.ProjectID,
		generation: c.generation,
	}
	go func() {
		items, err := service.LoadChatItems(req.chatID)
		a.submit(func() { a.applyChatDocRefresh(req, items, err) })
	}()
}

// chatOwnedByTranscript reports a projection built from a Claude transcript
// with no document rows yet. Opening the document layer later must not append
// the same history a second time.
func chatOwnedByTranscript(c *chatState) bool {
	transcript, document := false, false
	for _, it := range c.items {
		switch {
		case strings.HasPrefix(it.ID, historyRowPrefix):
			transcript = true
		case strings.HasPrefix(it.ID, docRowPrefix):
			document = true
		}
	}
	return transcript && !document
}

// applyChatDocRefresh installs one document re-read into an open projection.
// A read failure leaves the visible rows alone: the next document change
// tries again.
func (a *App) applyChatDocRefresh(req chatDocRefresh, items []ChatItem, err error) {
	if err != nil {
		return
	}
	c := a.chatByID(req.chatID)
	if c == nil {
		return
	}
	if c.generation != req.generation || c.meta.SessionID != req.sessionID ||
		c.meta.ProjectID != req.projectID {
		// The projection belongs to a state the chat has left.
		return
	}
	c.items = mergeDocRefreshRows(items, c.items)
	// touchItems invalidates the row memo; the list is keyed by row id, so
	// untouched rows keep the person's scroll anchor and an unchanged
	// selection is not re-made.
	c.touchItems()
	a.mirrorActive(c)
	a.pruneChatRowState()
}

// mergeDocRefreshRows merges fresh document rows into an existing projection.
// Document rows are authoritative and keep document order. A live row (an
// active sidecar's row that the document copy may lag behind) keeps its place
// for the same document id instead of being replaced; live rows with no document
// id are newer than the read and stay at the end. Document rows the read no
// longer returns are dropped.
func mergeDocRefreshRows(docRows, live []ChatItem) []ChatItem {
	liveByDocID := make(map[string]int, len(live))
	for i, it := range live {
		if it.DocID == "" || strings.HasPrefix(it.ID, docRowPrefix) {
			continue
		}
		liveByDocID[it.DocID] = i
	}
	used := make([]bool, len(live))
	out := make([]ChatItem, 0, len(docRows)+len(live))
	for _, docRow := range docRows {
		if i, ok := liveByDocID[docRow.DocID]; ok && !used[i] {
			used[i] = true
			out = append(out, live[i])
			continue
		}
		out = append(out, docRow)
	}
	for i, it := range live {
		if used[i] || strings.HasPrefix(it.ID, docRowPrefix) {
			continue
		}
		out = append(out, it)
	}
	return out
}

// replayChatDocHistory rebuilds a chat from its document. It goes through
// the same merge and notice path as a transcript replay, with the chat's
// current session and project as the request guard.
func (a *App) replayChatDocHistory(c *chatState) {
	if c == nil || a.localDocs == nil {
		return
	}
	service := a.localDocs
	req := &historyItem{
		chatID:     c.meta.ID,
		sessionID:  c.meta.SessionID,
		projectID:  c.meta.ProjectID,
		generation: c.generation,
		seq:        c.seq,
	}
	go func() {
		items, err := service.LoadChatItems(req.chatID)
		a.submit(func() { a.applyChatHistory(req, items, err) })
	}()
}

// The persisted payloads below are the doc package's chat op shapes.
type chatItemAdd struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Author    string `json:"author"`
	CreatedMS int64  `json:"created_ms"`
}

type chatTextChunk struct {
	ID     string `json:"id"`
	Device string `json:"device"`
	Seq    uint64 `json:"seq"`
	Text   string `json:"text"`
}

type chatFieldPayload struct {
	ID    string `json:"id"`
	Field string `json:"field"`
	Value any    `json:"value"`
}

type chatBlobPayload struct {
	ID        string `json:"id"`
	BlobID    string `json:"blob_id"`
	Name      string `json:"name,omitempty"`
	MediaType string `json:"media_type,omitempty"`
}

// chatFileRefJSON is the persisted form of a file chip. chatFileRef has
// unexported fields, so JSON would otherwise write an empty object.
type chatFileRefJSON struct {
	Path      string `json:"path"`
	Dir       bool   `json:"dir,omitempty"`
	Line      int    `json:"line,omitempty"`
	Tool      bool   `json:"tool,omitempty"`
	Counted   bool   `json:"counted,omitempty"`
	Added     int    `json:"added,omitempty"`
	Deleted   int    `json:"deleted,omitempty"`
	Patch     string `json:"patch,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// chatQuestionJSON is the persisted form of one AskUserQuestion question.
type chatQuestionJSON struct {
	Header      string                   `json:"header"`
	Question    string                   `json:"question"`
	MultiSelect bool                     `json:"multi_select,omitempty"`
	Options     []chatQuestionOptionJSON `json:"options,omitempty"`
}

type chatQuestionOptionJSON struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}
