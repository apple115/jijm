package core

import (
	"encoding/json"
	"time"
)

type ChatItem struct {
	ID string
	// DocID is the row's id in the chat document. It is empty for run cards
	// and transcript-replay rows, which are not persisted.
	DocID string
	// ReplyTo is the DocID of the user item whose turn produced this agent row
	// (assistant, tool, or permission). LoadChatItems groups rows with ReplyTo
	// under their owning user turn so a concurrent follow-up user message never
	// splices into an earlier turn's output.
	ReplyTo string
	Kind    ChatKind
	Text    string
	RunID   string // only for ChatRun
	// Time is when the transcript recorded the row. A live row is stamped
	// as it is appended; a replayed one keeps the session's timestamp. It
	// is zero for rows that predate the field or were assembled in memory.
	Time time.Time
	// Subagent marks a row a subagent produced inside a Task/Agent call.
	// The row stays in the chat and its document so replay and the model's
	// record are untouched, but the conversation view folds it away
	// (chat_rows.go) and it never becomes a Bot run's reply.
	Subagent bool

	// Images are the pictures attached to a person's message. They live in
	// memory only: never in settings, the chats document or the transcript.
	// A replayed transcript item carries placeholders with no Data.
	Images []ChatImage
	// Attachments are non-image files attached to a person's message. Their
	// bytes live in the same blob store as Images; the host materializes them
	// as files and tells the engine their paths.
	Attachments []ChatAttachment

	FileOrigin ChatFileOrigin
	Files      []ChatFileRef

	ToolName    string // Bash
	ToolDetail  string // the command
	ToolSummary string // shortened tool result
	// ToolInput is the raw tool_use input kept in the chat document so the
	// detail and file refs can be recomputed. It is drawn only in an
	// expanded tool row.
	ToolInput json.RawMessage
	ToolDone  bool
	ToolOK    bool
	// ToolEnd is when the call's result arrived. With Time it gives the
	// fold line's duration; it is zero for a call with no recorded finish.
	ToolEnd time.Time
	// ToolUnknown marks a replayed call whose transcript has no result.
	// It is not running, so the view must not spin forever.
	ToolUnknown bool

	IsErr bool // only for ChatNotice
	// Action is an optional control on a notice row: new-session or
	// open-log (orchestrator.go).
	Action string
	// ExecState is the host-owned execution state of a person's row
	// (M5 item.exec): queued, waiting_blob, running, done, error or
	// interrupted. Empty means the row was never queued. The phone renders
	// it as 排队中/等待附件/运行中/完成/失败/已中断.
	ExecState   string
	ExecAttempt int
	ExecError   string
	// Undelivered marks a person's message the sidecar never accepted. It
	// stays visible and can be sent again.
	Undelivered bool

	// A permission card is the in-chat approval channel. PermissionID is the
	// sidecar request id, PermissionState is pending / allowed / denied /
	// expired, and PermissionNote carries the SDK's prompt or decision reason.
	// The tool name and the full input live in ToolName / ToolDetail so the
	// card can be read before it is approved.
	PermissionID    int
	PermissionState string
	PermissionNote  string
	PermissionError string

	// Questions turns the permission row into an AskUserQuestion card. The
	// draft holds the in-memory selections and free text; Answers is kept
	// once submitted so the settled card shows what was chosen. All three
	// live only in memory.
	Questions       []ChatQuestion
	QuestionDraft   ChatQuestionDraft
	QuestionAnswers map[string]string
}

// ChatQuestion is one AskUserQuestion question as the UI renders it.
type ChatQuestion struct {
	Header      string
	Question    string
	MultiSelect bool
	Options     []ChatQuestionOption
}

// ChatQuestionOption is one choice in a ChatQuestion.
type ChatQuestionOption struct {
	Label       string
	Description string
}

// ChatQuestionDraft is the in-memory answer draft of one AskUserQuestion
// card. Slices are per question index; they are shared by every copy of the
// ChatItem, so the renderer and the submit path see the same selections.
type ChatQuestionDraft struct {
	Selected [][]string
	Other    []string
}

// FilesTarget names the machine and root directory the Files panel browses.
// Key identifies the run or project so a selection change reloads.
type FilesTarget struct {
	Key  string
	On   string
	Root string
}

// ChatFileOrigin is captured when a message arrives, including messages of
// an inactive chat. An unresolved project stays unresolved instead of falling
// back to local disk.
type ChatFileOrigin struct {
	ChatID    string
	ProjectID string
	Target    FilesTarget
	Err       string
}

// ChatFileEdit is one file-writing tool call's own edit, as its input
// carried it: a replaced span's old and new text, a write's whole new
// text, or one apply_patch file body's unified patch. The Agent changes
// panel replays these in order against the file's current text to rebuild
// the text before this chat's edits, which is the context a bare patch or
// a `git diff -U3` hunk cannot show. Ops live only in memory; the raw
// ToolInput they came from is what persists, and the panel reparses it.
type ChatFileEdit struct {
	Kind       string // replace, write or patch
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
	// A host-observed change stores immutable before/after snapshots. The
	// text fields carry the small-file snapshot to the journal UI so it
	// never has to reconstruct history from the file's current disk state.
	BeforeSnapshot string
	AfterSnapshot  string
	BeforeText     string
	AfterText      string
	Confidence     string // exact, scoped or inferred
	// Truncated marks a tool diff too large to keep. Silently dropping the
	// chip would leave the file looking like a plain read, so the row says
	// the diff was not kept.
	Truncated bool
}

// InsertTurnOrderedItem inserts row into items under its owning user turn
// (when row.ReplyTo matches a ChatUser's DocID) so in-memory live projections
// keep the same turn-grouped order as localstore.LoadChatItems.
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
