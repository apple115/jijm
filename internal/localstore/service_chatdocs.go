package localstore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"jijm/internal/core"
	"sort"
	"strings"
	"time"

	"jijm/internal/blobstore"
	"jijm/internal/doc"
)

// newDocItemID is the 16-hex id of one item in a chat document.
func newDocItemID() string { return NewLocalHexID() }

// ChatSummary holds the compact conversation metadata derived for chat lists
// and snapshots without keeping full item slices resident.
type ChatSummary struct {
	Preview        string
	AssistantTurns int
	LastExecError  string
	// ExecRunning is the durable running marker on a user item (the
	// executing host wrote it; it survives restarts and syncs with the
	// chat document to whichever host is looking).
	ExecRunning bool
}

// ChatSummary returns the compact preview, non-subagent assistant turn count,
// and latest exec error for one chat without populating chat_items or FTS.
func (s *Service) ChatSummary(chatID string) (ChatSummary, bool) {
	if s == nil || chatID == "" {
		return ChatSummary{}, false
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ChatSummary{}, false
	}
	if chat := s.chats[chatID]; chat != nil {
		preview, turns, lastErr, execRunning := core.ChatBoardSummary(chatItemsFromDoc(chat))
		s.mu.Unlock()
		return ChatSummary{Preview: preview, AssistantTurns: turns, LastExecError: lastErr, ExecRunning: execRunning}, true
	}
	idx, store := s.index, s.store
	s.mu.Unlock()

	if idx != nil {
		if entry, ok := idx.ValidEntry(store, chatID); ok && entry.HasSummary {
			return ChatSummary{
				Preview:        entry.Preview,
				AssistantTurns: entry.AssistantTurns,
				LastExecError:  entry.LastExecError,
				ExecRunning:    entry.HasRunningExec,
			}, true
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ChatSummary{}, false
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		s.mu.Unlock()
		return ChatSummary{}, false
	}
	preview, turns, lastErr, execRunning := core.ChatBoardSummary(chatItemsFromDoc(chat))
	s.mu.Unlock()
	s.scheduleIndexSave()
	return ChatSummary{Preview: preview, AssistantTurns: turns, LastExecError: lastErr, ExecRunning: execRunning}, true
}

// LoadChatItems rebuilds the conversation from one chat document. Items are
// ordered by (HLC, author, id), the document's own event order. It never
// reads a transcript.
func (s *Service) LoadChatItems(chatID string) ([]core.ChatItem, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ErrClosed
	}
	if chat := s.chats[chatID]; chat != nil {
		s.touchChatDocLocked(chatID)
		items := chatItemsFromDoc(chat)
		s.mu.Unlock()
		return items, nil
	}
	idx, store := s.index, s.store
	s.mu.Unlock()

	if idx != nil {
		if entry, ok := idx.ValidEntry(store, chatID); ok {
			if items, ok := idx.LoadChatItems(chatID, entry.VV); ok {
				return items, nil
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	_, loaded := s.chats[chatID]
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return nil, err
	}
	items := chatItemsFromDoc(chat)
	if !loaded && s.index != nil {
		s.queueChatItemCache(chatID, items, chat.VV)
	}
	return items, nil
}

func chatItemsFromDoc(chat *doc.ChatDoc) []core.ChatItem {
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
		row := chatItemFromDoc(entry.id, entry.item)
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

// chatItemFromDoc maps one document item onto the UI row. A permission card
// that was still pending when the process stopped becomes expired: only the
// live sidecar generation could have accepted the answer.
func chatItemFromDoc(id string, item *doc.Item) core.ChatItem {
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
	if value, ok := docIntField(item, "tool_end_ms"); ok && value > 0 {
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
	if value, ok := docIntField(item, "permission_id"); ok {
		out.PermissionID = value
	}
	out.ToolInput = docRawField(item, "tool_input")
	if len(out.ToolInput) == 0 || string(out.ToolInput) == "null" {
		out.ToolInput = nil
	}
	out.Files = docFilesField(item, "files")
	out.Questions = docQuestionsField(item, "questions")
	out.QuestionAnswers = docAnswersField(item, "question_answers")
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

// AppendChatItem writes one new row and its text, blobs and fields. The
// returned id is the document item id; item.DocID is reused when set.
func (s *Service) AppendChatItem(chatID string, item core.ChatItem) (string, error) {
	s.mu.Lock()
	docID, _, err := s.appendChatItemLocked(chatID, item)
	s.mu.Unlock()
	if err == nil {
		// Notify listeners (both the local executor and paired-host sync) that
		// this chat document has new local ops ready to push immediately.
		s.docChanged("chat-" + chatID)
	}
	return docID, err
}

// appendChatItemLocked is AppendChatItem under the service lock. stored
// reports that picture bytes were written to the blob store.
func (s *Service) appendChatItemLocked(chatID string, item core.ChatItem) (string, bool, error) {
	if s.closed {
		return "", false, ErrClosed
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
		blobIDs[i] = ChatBlobID(image, i)
		if image.BlobID != "" {
			// A referenced blob is already stored before its row references it.
			continue
		}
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
	attachmentIDs := make([]string, len(item.Attachments))
	attachmentSizes := make([]int64, len(item.Attachments))
	for i, attachment := range item.Attachments {
		attachmentIDs[i] = attachment.BlobID
		attachmentSizes[i] = attachment.Size
		if len(attachment.Data) > 0 && s.blobs != nil {
			stored, err := s.blobs.Put(attachment.Data)
			if err != nil {
				return "", storedBytes, err
			}
			attachmentIDs[i] = stored
			attachmentSizes[i] = int64(len(attachment.Data))
			storedBytes = true
			continue
		}
		if attachmentIDs[i] != "" && attachmentSizes[i] == 0 && s.blobs != nil {
			if size, err := s.blobs.Size(attachmentIDs[i]); err == nil {
				attachmentSizes[i] = size
			}
		}
	}
	createdMS := item.Time.UnixMilli()
	if item.Time.IsZero() {
		createdMS = time.Now().UnixMilli()
	}
	batch := make([]doc.Op, 0, 2+len(item.Images)+len(item.Attachments))
	addOp, err := s.applyChatOpLocked(chatID, "item.add", chatItemAdd{
		ID:        docID,
		Kind:      string(item.Kind),
		Author:    s.deviceID,
		CreatedMS: createdMS,
	})
	if err != nil {
		return docID, storedBytes, err
	}
	batch = append(batch, addOp)
	if item.Text != "" {
		textOp, err := s.applyChatOpLocked(chatID, "item.text", chatTextChunk{
			ID:     docID,
			Device: s.deviceID,
			Seq:    1,
			Text:   item.Text,
		})
		if err != nil {
			return docID, storedBytes, err
		}
		batch = append(batch, textOp)
	}
	for i, image := range item.Images {
		blobOp, err := s.applyChatOpLocked(chatID, "item.blob", chatBlobPayload{
			ID:        docID,
			BlobID:    blobIDs[i],
			Name:      image.Name,
			MediaType: image.MediaType,
		})
		if err != nil {
			return docID, storedBytes, err
		}
		batch = append(batch, blobOp)
	}
	for i, attachment := range item.Attachments {
		if attachmentIDs[i] == "" {
			continue
		}
		blobOp, err := s.applyChatOpLocked(chatID, "item.blob", chatBlobPayload{
			ID:        docID,
			BlobID:    attachmentIDs[i],
			Name:      attachment.Name,
			MediaType: attachment.MediaType,
			Size:      attachmentSizes[i],
		})
		if err != nil {
			return docID, storedBytes, err
		}
		batch = append(batch, blobOp)
	}
	if fields := chatItemDocFields(item); len(fields) > 0 {
		fieldOps, err := s.applyChatItemFieldsLocked(chatID, docID, fields)
		if err != nil {
			return docID, storedBytes, err
		}
		batch = append(batch, fieldOps...)
	}
	urgent := item.Kind == core.ChatUser || item.Kind == core.ChatPermission
	if err := s.enqueueChatOpsLocked(chatID, batch, urgent); err != nil {
		return docID, storedBytes, err
	}
	return docID, storedBytes, nil
}

// Blob returns the durable bytes one chat attachment this machine stores.
// The document holds only the content address; the bytes live in the blob
// store next to it.
func (s *Service) Blob(blobID string) ([]byte, error) {
	s.mu.Lock()
	blobs := s.blobs
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return nil, ErrClosed
	}
	if blobs == nil {
		return nil, blobstore.ErrNotFound
	}
	return blobs.Get(blobID)
}

// BlobSize returns the stored byte length of one attachment.
func (s *Service) BlobSize(blobID string) (int64, error) {
	s.mu.Lock()
	blobs := s.blobs
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return 0, ErrClosed
	}
	if blobs == nil {
		return 0, blobstore.ErrNotFound
	}
	return blobs.Size(blobID)
}

// MaterializeBlob writes one stored attachment to dest atomically so the
// host's engine can read the original file from a real path.
func (s *Service) MaterializeBlob(blobID, dest string) error {
	s.mu.Lock()
	blobs := s.blobs
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if blobs == nil {
		return blobstore.ErrNotFound
	}
	return blobs.CopyTo(blobID, dest)
}

// SetChatItemText updates one item's text. A growing text appends only the
// suffix chunk; any other change writes the full text as the LWW
// text_override field, so a rewritten assistant block is not duplicated.
func (s *Service) SetChatItemText(chatID, itemID, text string) error {
	s.mu.Lock()
	changed, err := s.setChatItemTextLocked(chatID, itemID, text)
	s.mu.Unlock()
	if err == nil && changed {
		s.docChanged("chat-" + chatID)
	}
	return err
}

func (s *Service) setChatItemTextLocked(chatID, itemID, text string) (bool, error) {
	if s.closed {
		return false, ErrClosed
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return false, err
	}
	item := chat.Items[itemID]
	if item == nil {
		return false, fmt.Errorf("app: chat %s item %s not found", chatID, itemID)
	}
	current := core.DocItemText(item)
	if text == current {
		return false, nil
	}
	_, overridden := item.Fields["text_override"]
	if !overridden && strings.HasPrefix(text, current) {
		if suffix := text[len(current):]; suffix != "" {
			err := s.appendChatOpWithUrgencyLocked(chatID, "item.text", chatTextChunk{
				ID:     itemID,
				Device: s.deviceID,
				Seq:    nextChatTextSeq(item, s.deviceID),
				Text:   suffix,
			}, false)
			return err == nil, err
		}
	}
	err = s.appendChatOpWithUrgencyLocked(chatID, "item.field", chatFieldPayload{
		ID:    itemID,
		Field: "text_override",
		Value: text,
	}, false)
	return err == nil, err
}

// SetChatItemFields updates several LWW fields in one batch: one lock and
// one goroutine-free call, not one write per field.
func (s *Service) SetChatItemFields(chatID, itemID string, fields map[string]any) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if chat.Items[itemID] == nil {
		s.mu.Unlock()
		return fmt.Errorf("app: chat %s item %s not found", chatID, itemID)
	}
	err = s.appendChatItemFieldsLocked(chatID, itemID, fields)
	s.mu.Unlock()
	if err == nil && len(fields) > 0 {
		s.docChanged("chat-" + chatID)
	}
	return err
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
func (s *Service) SetChatItemExec(chatID, itemID, state, hostID string, attempt int, errText string) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if chat.Items[itemID] == nil {
		s.mu.Unlock()
		return fmt.Errorf("app: chat %s item %s not found", chatID, itemID)
	}
	err = s.appendChatOpLocked(chatID, "item.exec", chatExecPayload{
		ItemID: itemID, State: state, HostID: hostID, Attempt: attempt, Error: errText,
	})
	s.mu.Unlock()
	if err == nil {
		s.docChanged("chat-" + chatID)
	}
	return err
}

// RetryChatItem writes an explicit item.retry for one person's row, which is
// the only way a failed or interrupted turn becomes runnable again (spec 9).
// A client and the bound host may both write it (spec 7.6); the op carries the
// next attempt so the host can tell a retry from a replay. The returned attempt
// is zero when nothing was written: the row is missing, is not one person's
// message, or is not in a terminal failure, so a double click or a stale row
// cannot queue a second turn for the same item.
func (s *Service) RetryChatItem(chatID, itemID string) (int, error) {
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
func (s *Service) retryChatItemLocked(chatID, itemID string) (attempt int, wrote bool, err error) {
	if s.closed {
		return 0, false, ErrClosed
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
func (s *Service) MarkRunningItemsInterrupted() error {
	_, err := s.StartupChatExecScan()
	return err
}

// ChatItemExec reports whether a chat document holds an item and its exec
// state ("" when it was never queued).
func (s *Service) ChatItemExec(chatID, itemID string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", false, ErrClosed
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

func (s *Service) applyChatItemFieldsLocked(chatID, itemID string, fields map[string]any) ([]doc.Op, error) {
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	ops := make([]doc.Op, 0, len(keys))
	for _, key := range keys {
		op, err := s.applyChatOpLocked(chatID, "item.field", chatFieldPayload{
			ID:    itemID,
			Field: key,
			Value: fields[key],
		})
		if err != nil {
			return nil, err
		}
		ops = append(ops, op)
	}
	return ops, nil
}

func (s *Service) appendChatItemFieldsLocked(chatID, itemID string, fields map[string]any) error {
	ops, err := s.applyChatItemFieldsLocked(chatID, itemID, fields)
	if err != nil {
		return err
	}
	return s.enqueueChatOpsLocked(chatID, ops, false)
}

func (s *Service) applyChatOpLocked(chatID, typ string, payload any) (doc.Op, error) {
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return doc.Op{}, err
	}
	seq := chat.VV[s.deviceID] + 1
	op, err := doc.NewOp("chat-"+chatID, s.deviceID, seq, s.nextHLC(), typ, payload)
	if err != nil {
		return doc.Op{}, err
	}
	if err := chat.Apply(op); err != nil {
		return doc.Op{}, fmt.Errorf("app: apply chat %s op: %w", chatID, err)
	}
	s.noteChatOpLocked(chatID, op)
	if typ == "item.exec" || typ == "item.retry" {
		s.reindexChatBlobWaitsLocked(chatID)
	}
	return op, nil
}

func (s *Service) enqueueChatOpsLocked(chatID string, ops []doc.Op, urgent bool) error {
	if len(ops) == 0 {
		return nil
	}
	s.invalidateChatItemsLocked(chatID)
	if s.writer != nil {
		s.writer.AppendChatOps(chatID, ops, urgent)
	} else if err := s.store.AppendChatOps(chatID, ops); err != nil {
		return fmt.Errorf("app: append chat %s op: %w", chatID, err)
	}
	s.maybeCompactChatLocked(chatID)
	return nil
}

func (s *Service) appendChatOpWithUrgencyLocked(chatID, typ string, payload any, urgent bool) error {
	op, err := s.applyChatOpLocked(chatID, typ, payload)
	if err != nil {
		return err
	}
	return s.enqueueChatOpsLocked(chatID, []doc.Op{op}, urgent)
}

func (s *Service) appendChatOpLocked(chatID, typ string, payload any) error {
	return s.appendChatOpWithUrgencyLocked(chatID, typ, payload, true)
}

func (s *Service) AppendChatOp(chatID, typ string, payload any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	return s.appendChatOpLocked(chatID, typ, payload)
}

func (s *Service) AppendChatOpAt(chatID, typ string, payload any, hlc doc.HLC) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return err
	}
	op, err := doc.NewOp("chat-"+chatID, s.deviceID, chat.VV[s.deviceID]+1, hlc, typ, payload)
	if err != nil {
		return err
	}
	if err := s.store.AppendChatOp(chatID, op); err != nil {
		return err
	}
	if err := chat.Apply(op); err != nil {
		return err
	}
	s.invalidateChatItemsLocked(chatID)
	return nil
}

func (s *Service) ChatDoc(chatID string) (*doc.ChatDoc, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return nil, err
	}
	return chat.CloneSnapshot(), nil
}

// chatItemDocFields is the initial LWW field set of one row. Zero values are
// omitted; a field that later changes is written explicitly by its update
// path.
func chatItemDocFields(item core.ChatItem) map[string]any {
	fields := make(map[string]any)
	switch item.Kind {
	case core.ChatTool:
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
	case core.ChatNotice:
		if item.IsErr {
			fields["is_err"] = true
		}
		if item.Action != "" {
			fields["action"] = item.Action
		}
	case core.ChatPermission:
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
		if questions := chatQuestionsJSONValue(item.Questions); len(questions) > 0 {
			fields["questions"] = questions
		}
		if len(item.QuestionAnswers) > 0 {
			fields["question_answers"] = item.QuestionAnswers
		}
	}
	if files := chatFileRefsJSONValue(item.Files); len(files) > 0 {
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
	if item.ReplyTo != "" {
		fields["reply_to"] = item.ReplyTo
	}
	return fields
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
func ChatBlobID(image core.ChatImage, index int) string {
	if image.BlobID != "" {
		return image.BlobID
	}
	if len(image.Data) > 0 {
		sum := sha256.Sum256(image.Data)
		return hex.EncodeToString(sum[:])
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("placeholder\x00%s\x00%s\x00%d",
		image.Name, image.MediaType, index)))
	return hex.EncodeToString(sum[:])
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

func docFilesField(item *doc.Item, name string) []core.ChatFileRef {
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

func docQuestionsField(item *doc.Item, name string) []core.ChatQuestion {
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

// SameChatFileRefs compares two file chip lists element by element.
// Ops are not persisted, so they never take part: only the stored
// fields of each chip are compared.
func SameChatFileRefs(a, b []core.ChatFileRef) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Path != y.Path || x.Dir != y.Dir || x.Line != y.Line || x.Anchor != y.Anchor ||
			x.Tool != y.Tool || x.Counted != y.Counted || x.Added != y.Added || x.Deleted != y.Deleted ||
			x.Patch != y.Patch || x.BeforeSnapshot != y.BeforeSnapshot ||
			x.AfterSnapshot != y.AfterSnapshot || x.BeforeText != y.BeforeText ||
			x.AfterText != y.AfterText || x.Confidence != y.Confidence || x.Truncated != y.Truncated {
			return false
		}
	}
	return true
}

// ChatFilesFieldValue is the persisted value of a files field. An empty list
// is written explicitly so it clears chips a previous value left behind.
func ChatFilesFieldValue(files []core.ChatFileRef) []chatFileRefJSON {
	if stored := chatFileRefsJSONValue(files); len(stored) > 0 {
		return stored
	}
	return []chatFileRefJSON{}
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
	Size      int64  `json:"size,omitempty"`
}

// chatFileRefJSON is the persisted form of a file chip. chatFileRef has
// unexported fields, so JSON would otherwise write an empty object.
type chatFileRefJSON struct {
	Path           string `json:"path"`
	Dir            bool   `json:"dir,omitempty"`
	Line           int    `json:"line,omitempty"`
	Tool           bool   `json:"tool,omitempty"`
	Counted        bool   `json:"counted,omitempty"`
	Added          int    `json:"added,omitempty"`
	Deleted        int    `json:"deleted,omitempty"`
	Patch          string `json:"patch,omitempty"`
	BeforeSnapshot string `json:"before_snapshot,omitempty"`
	AfterSnapshot  string `json:"after_snapshot,omitempty"`
	BeforeText     string `json:"before_text,omitempty"`
	AfterText      string `json:"after_text,omitempty"`
	Confidence     string `json:"confidence,omitempty"`
	Truncated      bool   `json:"truncated,omitempty"`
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
