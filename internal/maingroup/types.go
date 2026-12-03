// Package maingroup implements the single-host main group: one durable,
// chronological feed per project in a local workspace where a person can
// address a message to that project's Bot.
//
// The feed is not a chat. It never becomes a model turn by itself; an addressed
// message is delivered as one durable user item in the Bot's own chat document,
// where the existing chat executor runs it in order. An unaddressed message
// stays in the project feed. Delivery, memory writes and replies are recorded
// per message, so a failure is visible and retryable with the original id.
package maingroup

import (
	"errors"
	"strings"
	"time"
)

// Item kinds. A reply is an assistant row projected back into the feed.
const (
	ItemKindUser   = "user"
	ItemKindReply  = "assistant"
	ItemKindNotice = "notice"
)

// Item states. StateRecorded is an ordinary feed-only message.
const (
	StateRecorded      = "recorded"
	StatePending       = "pending"
	StateWaitingMemory = "waiting_memory"
	StateDelivering    = "delivering"
	StateQueued        = "queued"
	StateRunning       = "running"
	StateDone          = "done"
	StateError         = "error"
	StateInterrupted   = "interrupted"
)

// Memory write states for one message.
const (
	MemoryPending   = "pending"
	MemoryWriting   = "writing"
	MemoryCommitted = "committed"
	MemoryFailed    = "failed"
)

// Errors a caller can test for.
var (
	// ErrEmptyMessage means there is nothing to record.
	ErrEmptyMessage = errors.New("main group: message text is required")
	// ErrMessageMissing means the group message id is unknown.
	ErrMessageMissing = errors.New("main group: message is not in the feed")
	// ErrSourceMissing means a memory write lost the message it must cite.
	ErrSourceMissing = errors.New("main group: the source message is unavailable")
	// ErrNoTarget means the message has no Bot to deliver to.
	ErrNoTarget = errors.New("main group: message has no Bot target")
	// ErrNotRetryable means the message is not in a failed state.
	ErrNotRetryable = errors.New("main group: message is not retryable")
	// ErrIDConflict means a stable message id was reused with a different
	// sender, body or destination. The original row is never reinterpreted.
	ErrIDConflict = errors.New("main group: message id was reused with a different payload")
	// ErrProjectRequired means a feed or operation did not name its project.
	ErrProjectRequired = errors.New("main group: project id is required")
	// ErrForeignTarget means an addressed message names a Bot outside this
	// project feed.
	ErrForeignTarget = errors.New("main group: target belongs to another project")
)

// Target is the stable identity captured when a Bot is selected. Names are a
// display snapshot only: delivery and retry resolve ProjectID and BotID, so a
// rename never reinterprets the mention.
type Target struct {
	ProjectID   string `json:"project_id"`
	BotID       string `json:"bot_id"`
	BotName     string `json:"bot_name,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
	HostID      string `json:"host_id,omitempty"`
}

// Clone detaches a target from the caller's value.
func (t Target) Clone() Target { return t }

// Valid reports whether the target names a Bot.
func (t Target) Valid() bool {
	return strings.TrimSpace(t.ProjectID) != "" && strings.TrimSpace(t.BotID) != ""
}

// Key is the execution scope: one Bot in one project.
func (t Target) Key() string {
	return strings.TrimSpace(t.ProjectID) + "\x1f" + strings.TrimSpace(t.BotID)
}

// Label is the disambiguated display name: a Bot name plus its project.
func (t Target) Label() string {
	name := strings.TrimSpace(t.BotName)
	if name == "" {
		name = strings.TrimSpace(t.BotID)
	}
	project := strings.TrimSpace(t.ProjectName)
	if project == "" {
		project = strings.TrimSpace(t.ProjectID)
	}
	if project == "" {
		return name
	}
	return name + " · " + project
}

// Association is a chat or row a delivered message produced or selected, such
// as a work chat opened by the Bot's chat_new call.
type Association struct {
	ChatID string `json:"chat_id"`
	Title  string `json:"title,omitempty"`
	RowID  string `json:"row_id,omitempty"`
	Kind   string `json:"kind,omitempty"`
}

// Item is one durable feed row.
type Item struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	Text    string    `json:"text,omitempty"`
	Author  string    `json:"author,omitempty"`
	Time    time.Time `json:"time"`
	ReplyTo string    `json:"reply_to,omitempty"`
	Target  Target    `json:"target,omitempty"`

	State   string `json:"state,omitempty"`
	Error   string `json:"error,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
	// Sender is the authenticated device that submitted a message over RPC.
	// Local rows leave it empty. It is part of the idempotency key, so two
	// devices cannot reinterpret each other's stable message id.
	Sender string `json:"sender,omitempty"`

	// ChatID, ChatTitle and RowID link an addressed message or a reply to the
	// chat and row that owns it.
	ChatID    string `json:"chat_id,omitempty"`
	ChatTitle string `json:"chat_title,omitempty"`
	RowID     string `json:"row_id,omitempty"`

	// Memory is the optional scoped remember attached to this message.
	MemoryScope string   `json:"memory_scope,omitempty"`
	MemoryState string   `json:"memory_state,omitempty"`
	MemoryID    string   `json:"memory_id,omitempty"`
	MemoryError string   `json:"memory_error,omitempty"`
	MemoryIDs   []string `json:"memory_ids,omitempty"`
	// Requires names memory messages whose failed write blocked this task.
	Requires []string `json:"requires,omitempty"`

	Associations []Association `json:"associations,omitempty"`
}

// Clone detaches the slices.
func (i Item) Clone() Item {
	i.MemoryIDs = append([]string(nil), i.MemoryIDs...)
	i.Requires = append([]string(nil), i.Requires...)
	i.Associations = append([]Association(nil), i.Associations...)
	return i
}

// Delivery is what a delivery port reports after the prompt is durably in the
// Bot's chat document.
type Delivery struct {
	ChatID    string
	ChatTitle string
	RowID     string
}

// DeliveryPort writes an addressed prompt into the Bot's own chat document and
// retries one that is already there. Both operations must be idempotent on
// Item.ID.
type DeliveryPort interface {
	Deliver(ctx Context, item Item) (Delivery, error)
	Retry(ctx Context, item Item) (Delivery, error)
}

// MemoryPort writes one scoped memory entry with a source pointer.
type MemoryPort interface {
	Remember(ctx Context, item Item, scope string) (entryID string, err error)
}

// Context is the small part of context.Context this package needs; it keeps
// tests independent of cancellation plumbing while production passes a real
// context.
type Context interface {
	Done() <-chan struct{}
	Err() error
}

// Store is the durable feed. Update receives the complete item so an adapter
// can rewrite every derived field without a patch language.
type Store interface {
	Load(ctx Context) ([]Item, error)
	Append(ctx Context, item Item) error
	Update(ctx Context, item Item) error
}
