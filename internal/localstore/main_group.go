package localstore

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/doc"
)

// The main group is one document per local workspace. It reuses the chat
// document machinery (ops, HLC, LWW fields, blobs, sync) but is never a chat:
// its rows never enter the chat executor, and it has no workspace chat row.
const (
	// MainGroupChatPrefix marks a document as a main group feed. The prefix can
	// never collide with a generated chat id (lower-case hex).
	MainGroupChatPrefix = "maingroup-"
	// MainGroupDeliveryAuthor is the synthetic author of a prompt delivered
	// into a Bot chat. It differs from this device's id, so the ordinary chat
	// executor treats the row as durable work to run exactly once.
	MainGroupDeliveryAuthor = "maingroup-delivery"
)

// MainGroupChatID is the stable feed id of one project in one workspace. The
// project id is explicit so two projects never share history, even when they
// use the same Bot name or message id.
func MainGroupChatID(workspaceID, projectID string) string {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		workspaceID = "local"
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return ""
	}
	return MainGroupChatPrefix + workspaceID + "-" + projectID
}

// LegacyMainGroupChatID is the one workspace-wide feed written before main
// groups became project-scoped. It is read-only history: new rows never go
// here, and a row without a verifiable project is never copied into a project
// feed.
func LegacyMainGroupChatID(workspaceID string) string {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		workspaceID = "local"
	}
	return MainGroupChatPrefix + workspaceID
}

// IsMainGroupChatID reports whether id names a main group document. Every
// execution entry point refuses these documents.
func IsMainGroupChatID(id string) bool {
	return strings.HasPrefix(strings.TrimSpace(id), MainGroupChatPrefix)
}

// MainGroupRow is one durable feed row as the app adapter reads it. Fields is
// the row's LWW field map; the adapter owns their names.
type MainGroupRow struct {
	ID        string
	Kind      string
	Text      string
	Author    string
	CreatedMS int64
	Fields    map[string]any
}

// MainGroupChatID returns one project's feed id in this workspace.
func (s *Service) MainGroupChatID(projectID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return MainGroupChatID(s.workspace.WorkspaceID, projectID)
}

// LegacyMainGroupChatID returns the pre-project workspace feed id.
func (s *Service) LegacyMainGroupChatID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return LegacyMainGroupChatID(s.workspace.WorkspaceID)
}

// MainGroupRows returns one project's feed in document order.
func (s *Service) MainGroupRows(projectID string) ([]MainGroupRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	chatID := MainGroupChatID(s.workspace.WorkspaceID, projectID)
	if chatID == "" {
		return nil, fmt.Errorf("app: main group project id is required")
	}
	return s.mainGroupRowsLocked(chatID)
}

// MainGroupLegacyRows returns the pre-project workspace feed. It is read-only
// history used only by the explicit, provenance-checked import.
func (s *Service) MainGroupLegacyRows() ([]MainGroupRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	return s.mainGroupRowsLocked(LegacyMainGroupChatID(s.workspace.WorkspaceID))
}

func (s *Service) mainGroupRowsLocked(chatID string) ([]MainGroupRow, error) {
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
		if item != nil {
			entries = append(entries, entry{id: id, item: item})
		}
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
	out := make([]MainGroupRow, 0, len(entries))
	for _, entry := range entries {
		fields := make(map[string]any, len(entry.item.Fields))
		for name, field := range entry.item.Fields {
			fields[name] = field.Value
		}
		out = append(out, MainGroupRow{
			ID:        entry.id,
			Kind:      entry.item.Kind,
			Text:      core.DocItemText(entry.item),
			Author:    entry.item.Author,
			CreatedMS: entry.item.CreatedMS,
			Fields:    fields,
		})
	}
	return out, nil
}

// AppendMainGroupRow records one feed row. A row with an existing id is not
// appended twice; its fields are merged so a replayed write is a no-op rather
// than a duplicate message.
func (s *Service) AppendMainGroupRow(projectID, rowID, kind, text string, fields map[string]any) (string, bool, error) {
	rowID = strings.TrimSpace(rowID)
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = "user"
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return "", false, ErrClosed
	}
	chatID := MainGroupChatID(s.workspace.WorkspaceID, projectID)
	if chatID == "" {
		s.mu.Unlock()
		return "", false, fmt.Errorf("app: main group project id is required")
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		s.mu.Unlock()
		return "", false, err
	}
	if rowID != "" && chat.Items[rowID] != nil {
		if len(fields) > 0 {
			err = s.appendChatItemFieldsLocked(chatID, rowID, fields)
		}
		s.mu.Unlock()
		if err != nil {
			return rowID, false, err
		}
		s.docChanged("chat-" + chatID)
		return rowID, false, nil
	}
	id, err := s.appendMainGroupRowLocked(chatID, rowID, kind, s.deviceID, text, fields)
	s.mu.Unlock()
	if err != nil {
		return id, false, err
	}
	s.docChanged("chat-" + chatID)
	return id, true, nil
}

// UpdateMainGroupRow merges fields into one existing feed row.
func (s *Service) UpdateMainGroupRow(projectID, rowID string, fields map[string]any) error {
	rowID = strings.TrimSpace(rowID)
	if rowID == "" || len(fields) == 0 {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	chatID := MainGroupChatID(s.workspace.WorkspaceID, projectID)
	if chatID == "" {
		s.mu.Unlock()
		return fmt.Errorf("app: main group project id is required")
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if chat.Items[rowID] == nil {
		s.mu.Unlock()
		return fmt.Errorf("app: main group row %s not found", rowID)
	}
	err = s.appendChatItemFieldsLocked(chatID, rowID, fields)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.docChanged("chat-" + chatID)
	return nil
}

// ChatItemFields returns one chat document row's LWW fields. It is how the
// executor learns which main group message a delivered prompt belongs to.
func (s *Service) ChatItemFields(chatID, itemID string) (map[string]any, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, false, ErrClosed
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return nil, false, err
	}
	item := chat.Items[itemID]
	if item == nil {
		return nil, false, nil
	}
	fields := make(map[string]any, len(item.Fields))
	for name, field := range item.Fields {
		fields[name] = field.Value
	}
	return fields, true, nil
}

// AppendMainGroupDelivery writes one addressed prompt as a durable user row
// in a Bot chat. The id is stable, so a replay after a crash finds the row it
// already wrote instead of appending a second turn. The synthetic author is
// what makes the local chat executor claim it.
func (s *Service) AppendMainGroupDelivery(chatID, rowID, text string, fields map[string]any) (bool, error) {
	chatID = strings.TrimSpace(chatID)
	rowID = strings.TrimSpace(rowID)
	if chatID == "" || rowID == "" {
		return false, fmt.Errorf("app: main group delivery needs a chat and row id")
	}
	if IsMainGroupChatID(chatID) {
		return false, fmt.Errorf("app: a main group feed cannot run a turn")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false, ErrClosed
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		s.mu.Unlock()
		return false, err
	}
	if chat.Items[rowID] != nil {
		if len(fields) > 0 {
			err = s.appendChatItemFieldsLocked(chatID, rowID, fields)
		}
		s.mu.Unlock()
		if err != nil {
			return false, err
		}
		s.docChanged("chat-" + chatID)
		return false, nil
	}
	id, err := s.appendMainGroupRowLocked(chatID, rowID, "user", MainGroupDeliveryAuthor, text, fields)
	if err != nil {
		return false, err
	}
	_ = id
	s.mu.Unlock()
	s.docChanged("chat-" + chatID)
	return true, nil
}

// appendMainGroupRowLocked writes the row's add/text/fields ops. The caller
// holds the lock and announces the document change.
func (s *Service) appendMainGroupRowLocked(chatID, rowID, kind, author, text string, fields map[string]any) (string, error) {
	if author == "" {
		author = s.deviceID
	}
	if rowID == "" {
		rowID = newDocItemID()
	}
	batch := make([]doc.Op, 0, 2+len(fields))
	addOp, err := s.applyChatOpLocked(chatID, "item.add", chatItemAdd{
		ID:        rowID,
		Kind:      kind,
		Author:    author,
		CreatedMS: time.Now().UnixMilli(),
	})
	if err != nil {
		return rowID, err
	}
	batch = append(batch, addOp)
	if text != "" {
		textOp, err := s.applyChatOpLocked(chatID, "item.text", chatTextChunk{
			ID: rowID, Device: s.deviceID, Seq: 1, Text: text,
		})
		if err != nil {
			return rowID, err
		}
		batch = append(batch, textOp)
	}
	if len(fields) > 0 {
		fieldOps, err := s.applyChatItemFieldsLocked(chatID, rowID, fields)
		if err != nil {
			return rowID, err
		}
		batch = append(batch, fieldOps...)
	}
	if err := s.enqueueChatOpsLocked(chatID, batch, true); err != nil {
		return rowID, err
	}
	return rowID, nil
}
