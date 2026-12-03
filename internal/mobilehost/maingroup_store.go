package mobilehost

import (
	"encoding/json"
	"strings"
	"time"

	"jijm/internal/localstore"
	"jijm/internal/maingroup"
)

// MainGroupStore is the durable feed adapter shared by the in-process desktop
// runtime and the headless host. Both processes open the same workspace and
// must interpret a feed row identically; the field names below are private to
// this adapter and never leave the document layer.
type MainGroupStore struct {
	svc       *localstore.Service
	projectID string
}

func NewMainGroupStore(svc *localstore.Service, projectID string) *MainGroupStore {
	return &MainGroupStore{svc: svc, projectID: strings.TrimSpace(projectID)}
}

func (s *MainGroupStore) Load(maingroup.Context) ([]maingroup.Item, error) {
	rows, err := s.svc.MainGroupRows(s.projectID)
	if err != nil {
		return nil, err
	}
	out := make([]maingroup.Item, 0, len(rows))
	for _, row := range rows {
		out = append(out, MainGroupItemFromRow(row))
	}
	return out, nil
}

func (s *MainGroupStore) Append(_ maingroup.Context, item maingroup.Item) error {
	_, _, err := s.svc.AppendMainGroupRow(s.projectID, item.ID, item.Kind, item.Text, MainGroupItemFields(item))
	return err
}

func (s *MainGroupStore) Update(_ maingroup.Context, item maingroup.Item) error {
	return s.svc.UpdateMainGroupRow(s.projectID, item.ID, MainGroupItemFields(item))
}

// MainGroupChatID names one project's feed document the workspace host writes.
func MainGroupChatID(docs *localstore.Service, projectID string) string {
	if docs == nil {
		return ""
	}
	return docs.MainGroupChatID(projectID)
}

// LegacyMainGroupChatID names the pre-project workspace feed. It is read-only
// history.
func LegacyMainGroupChatID(docs *localstore.Service) string {
	if docs == nil {
		return ""
	}
	return docs.LegacyMainGroupChatID()
}

// MainGroupItemFields is the durable shape of one feed row.
func MainGroupItemFields(item maingroup.Item) map[string]any {
	fields := map[string]any{
		"main_state":   item.State,
		"main_attempt": item.Attempt,
	}
	if item.Error != "" {
		fields["main_error"] = item.Error
	}
	if item.ReplyTo != "" {
		fields["main_reply_to"] = item.ReplyTo
	}
	if item.Sender != "" {
		fields["main_sender"] = item.Sender
	}
	if item.Target.Valid() {
		fields["main_target"] = item.Target
	}
	if item.ChatID != "" {
		fields["main_chat_id"] = item.ChatID
	}
	if item.ChatTitle != "" {
		fields["main_chat_title"] = item.ChatTitle
	}
	if item.RowID != "" {
		fields["main_row_id"] = item.RowID
	}
	if item.MemoryScope != "" {
		fields["main_memory_scope"] = item.MemoryScope
	}
	if item.MemoryState != "" {
		fields["main_memory_state"] = item.MemoryState
	}
	if item.MemoryID != "" {
		fields["main_memory_id"] = item.MemoryID
	}
	if item.MemoryError != "" {
		fields["main_memory_error"] = item.MemoryError
	}
	fields["main_memory_ids"] = item.MemoryIDs
	fields["main_requires"] = item.Requires
	fields["main_associations"] = item.Associations
	return fields
}

func MainGroupItemFromRow(row localstore.MainGroupRow) maingroup.Item {
	item := maingroup.Item{
		ID:     row.ID,
		Kind:   row.Kind,
		Text:   row.Text,
		Author: row.Author,
	}
	if row.CreatedMS != 0 {
		item.Time = time.UnixMilli(row.CreatedMS)
	}
	item.State = docString(row.Fields, "main_state")
	item.Error = docString(row.Fields, "main_error")
	item.Attempt = docInt(row.Fields, "main_attempt")
	item.ReplyTo = docString(row.Fields, "main_reply_to")
	item.Sender = docString(row.Fields, "main_sender")
	item.Target = docTarget(row.Fields["main_target"])
	item.ChatID = docString(row.Fields, "main_chat_id")
	item.ChatTitle = docString(row.Fields, "main_chat_title")
	item.RowID = docString(row.Fields, "main_row_id")
	item.MemoryScope = docString(row.Fields, "main_memory_scope")
	item.MemoryState = docString(row.Fields, "main_memory_state")
	item.MemoryID = docString(row.Fields, "main_memory_id")
	item.MemoryError = docString(row.Fields, "main_memory_error")
	item.MemoryIDs = docStrings(row.Fields["main_memory_ids"])
	item.Requires = docStrings(row.Fields["main_requires"])
	item.Associations = docAssociations(row.Fields["main_associations"])
	if item.Kind == "" {
		item.Kind = maingroup.ItemKindUser
	}
	return item
}

// MainGroupDeliveryFields marks one prompt row in a Bot chat as the durable
// delivery of a feed message. The executor reads the source fields back when
// it settles the turn, which is how a reply is projected exactly once.
func MainGroupDeliveryFields(item maingroup.Item, workspace string) map[string]any {
	if strings.TrimSpace(workspace) == "" {
		workspace = "local"
	}
	projectID := strings.TrimSpace(item.Target.ProjectID)
	return map[string]any{
		"main_group_message_id": item.ID,
		"main_group_workspace":  workspace,
		"main_group_project_id": projectID,
		"main_group_target":     item.Target,
		"main_group_source":     "maingroup/" + workspace + "/" + projectID + "/" + item.ID,
	}
}

// MainGroupPromptText is the user turn the Bot receives for one addressed
// message. A committed memory prerequisite is named explicitly; the Bot still
// owns reading it, and a missing entry must be reported rather than guessed.
func MainGroupPromptText(item maingroup.Item) string {
	var b strings.Builder
	b.WriteString("[主群组消息]\n")
	b.WriteString(item.Text)
	if len(item.MemoryIDs) > 0 {
		b.WriteString("\n\n[主群组记忆前置] 已提交记忆条目：")
		b.WriteString(strings.Join(item.MemoryIDs, "、"))
		b.WriteString("。回答前请先用 memory_search 读取这些条目；如果读取不到，请明确说明前置记忆不可用，不要猜测。")
	}
	return b.String()
}

// MainGroupMessageIDFromFields reads the feed message a delivered chat row
// belongs to. The executor settle hook uses it to find the row it must update.
func MainGroupMessageIDFromFields(fields map[string]any) string {
	value, _ := fields["main_group_message_id"].(string)
	return strings.TrimSpace(value)
}

func docString(fields map[string]any, name string) string {
	if value, ok := fields[name].(string); ok {
		return value
	}
	return ""
}

func docInt(fields map[string]any, name string) int {
	switch value := fields[name].(type) {
	case float64:
		return int(value)
	case int:
		return value
	case json.Number:
		n, err := value.Int64()
		if err == nil {
			return int(n)
		}
	}
	return 0
}

func docStrings(value any) []string {
	raw, err := json.Marshal(value)
	if err != nil || string(raw) == "null" {
		return nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

func docTarget(value any) maingroup.Target {
	raw, err := json.Marshal(value)
	if err != nil {
		return maingroup.Target{}
	}
	var out maingroup.Target
	if err := json.Unmarshal(raw, &out); err != nil {
		return maingroup.Target{}
	}
	return out
}

func docAssociations(value any) []maingroup.Association {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var out []maingroup.Association
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}
