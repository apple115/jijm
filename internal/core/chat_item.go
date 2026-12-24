package core

import (
	"encoding/json"
	"time"
)

type ChatItem struct {
	ID string

	DocID string

	ReplyTo string
	Kind    ChatKind
	Text    string
	RunID   string

	Time time.Time

	Subagent bool

	Images []ChatImage

	Attachments []ChatAttachment

	FileOrigin ChatFileOrigin
	Files      []ChatFileRef

	ToolName    string
	ToolDetail  string
	ToolSummary string

	ToolInput json.RawMessage
	ToolDone  bool
	ToolOK    bool

	ToolEnd time.Time

	ToolUnknown bool

	IsErr bool

	Action string

	ExecState   string
	ExecAttempt int
	ExecError   string

	Undelivered bool

	PermissionID    int
	PermissionState string
	PermissionNote  string
	PermissionError string

	Questions       []ChatQuestion
	QuestionDraft   ChatQuestionDraft
	QuestionAnswers map[string]string
}

type ChatQuestion struct {
	Header      string
	Question    string
	MultiSelect bool
	Options     []ChatQuestionOption
}

type ChatQuestionOption struct {
	Label       string
	Description string
}

type ChatQuestionDraft struct {
	Selected [][]string
	Other    []string
}

type FilesTarget struct {
	Key  string
	On   string
	Root string
}

type ChatFileOrigin struct {
	ChatID    string
	ProjectID string
	Target    FilesTarget
	Err       string
}

type ChatFileEdit struct {
	Kind       string
	OldText    string
	NewText    string
	Patch      string
	AddFile    bool
	DeleteFile bool
	ReplaceAll bool
	Overwrite  bool
}

type ChatFileRef struct {
	Path           string
	Dir            bool
	Line           int
	Anchor         string
	Tool           bool
	Counted        bool
	Added, Deleted int
	Patch          string
	Ops            []ChatFileEdit

	BeforeSnapshot string
	AfterSnapshot  string
	BeforeText     string
	AfterText      string
	Confidence     string

	Truncated bool
}

func InsertTurnOrderedItem(items []ChatItem, row ChatItem) []ChatItem {
	if row.Kind == ChatUser || row.ReplyTo == "" {
		return append(items, row)
	}
	userIdx := -1
	for i := len(items) - 1; i >= 0; i-- {
		if items[i].Kind == ChatUser && items[i].DocID == row.ReplyTo {
			userIdx = i
			break
		}
	}
	if userIdx < 0 {
		return append(items, row)
	}
	insertAt := userIdx + 1
	for insertAt < len(items) && items[insertAt].Kind != ChatUser &&
		(items[insertAt].ReplyTo == "" || items[insertAt].ReplyTo == row.ReplyTo) {
		insertAt++
	}
	if insertAt == len(items) {
		return append(items, row)
	}
	items = append(items, ChatItem{})
	copy(items[insertAt+1:], items[insertAt:])
	items[insertAt] = row
	return items
}
