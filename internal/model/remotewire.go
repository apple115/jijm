package model

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"jijm/internal/localsync"
	"math/big"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

// BlobCheckResult is blob.check's result: the requested ids this host does
// not hold, in request order.
type BlobCheckResult struct {
	Missing []string `json:"missing"`
}

// BlobGetResult is one page of a blob. Data is raw bytes; encoding/json
// renders it as base64. Next is the offset after this page, and EOF says the
// blob ended at or before it.
type BlobGetResult struct {
	Data []byte `json:"data"`
	Next int64  `json:"next"`
	EOF  bool   `json:"eof"`
}

// BlobPutResult acknowledges one blob.put chunk. Received echoes the chunk's
// seq so a client can resume after a reconnect.
type BlobPutResult struct {
	Received uint64 `json:"received"`
}

// BotBoardGroup is one heading and its rows. Every response carries the four
// groups in BotBoardGroupKeys order.
type BotBoardGroup struct {
	Key   string        `json:"key"`
	Title string        `json:"title"`
	Rows  []BotBoardRow `json:"rows"`
}

// BotBoardGroupKeys returns the wire order of the four board groups. Every
// bot.board response carries all four, in this order, whether or not they have
// rows, so a client can draw four stable headings.
func BotBoardGroupKeys() []string {
	return append([]string(nil), botBoardGroupOrder...)
}

// BotBoardResult is bot.board's reply: one project's deterministic board.
type BotBoardResult struct {
	ProjectID string          `json:"project_id"`
	Groups    []BotBoardGroup `json:"groups"`
}

// BotBoardRow is one board line: the three things the design allows, plus the
// chat the row jumps to.
type BotBoardRow struct {
	// ChatID is the jump target: opening the row opens this chat.
	ChatID         string `json:"chat_id"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	LastActivityMS int64  `json:"last_activity_ms"`
}

// BotCreateResult is bot.create's reply: the new bot id, its project, its
// dedicated bot chat id and its effective name.
type BotCreateResult struct {
	BotID     string `json:"bot_id"`
	ProjectID string `json:"project_id"`
	ChatID    string `json:"chat_id"`
	Name      string `json:"name"`
}

// BotDeleteResult is bot.delete's reply: the removed standalone bot home,
// the chats archived by the delete, and any projects unassigned from it.
type BotDeleteResult struct {
	HomeID          string   `json:"home_id"`
	BotID           string   `json:"bot_id"`
	ArchivedChatIDs []string `json:"archived_chat_ids,omitempty"`
	UnassignedIDs   []string `json:"unassigned_project_ids,omitempty"`
}

// BotGoal is one project goal with its plan, progress and links.
type BotGoal struct {
	ProjectID string            `json:"project_id,omitempty"`
	ID        string            `json:"id"`
	Title     string            `json:"title"`
	Status    string            `json:"status"`
	Plan      []BotGoalStep     `json:"plan"`
	Progress  []BotGoalProgress `json:"progress"`
	Chats     []string          `json:"chats"`
	Runs      []string          `json:"runs"`
	UpdatedMS int64             `json:"updated_ms"`
}

// BotGoalProgress is one conclusion recorded after a run.
type BotGoalProgress struct {
	AtMS       int64  `json:"at_ms"`
	Conclusion string `json:"conclusion"`
}

// BotGoalStep is one plan step of a goal.
type BotGoalStep struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// BotGoalsResult is bot.goals' reply.
type BotGoalsResult struct {
	ProjectID string    `json:"project_id"`
	Goals     []BotGoal `json:"goals"`
	Truncated bool      `json:"truncated,omitempty"`
}

type BotMemoryEdit struct {
	HomeID    string `json:"home_id"`
	BotID     string `json:"bot_id"`
	ID        string `json:"id,omitempty"`
	Revision  string `json:"revision,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	Scope     string `json:"scope,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Body      string `json:"body,omitempty"`
	Fact      bool   `json:"fact,omitempty"`
}

// BotMemoryEntry is one curated memory. Core and Fact mirror the desktop's
// 核心 and 事实 split: Core is behavior memory injected into the prompt, Fact
// is data that is only retrieved. Active is false for superseded or expired
// entries, which stay visible so "since when is this no longer true" has an
// answer.
type BotMemoryEntry struct {
	ProjectID  string   `json:"project_id,omitempty"`
	BotID      string   `json:"bot_id,omitempty"`
	Source     string   `json:"source,omitempty"`
	Confidence string   `json:"confidence,omitempty"`
	CreatedMS  int64    `json:"created_ms,omitempty"`
	Revision   string   `json:"revision,omitempty"`
	Truncated  bool     `json:"truncated,omitempty"`
	ID         string   `json:"id"`
	Scope      string   `json:"scope"`
	Kind       string   `json:"kind"`
	Body       string   `json:"body"`
	Tags       []string `json:"tags,omitempty"`
	Active     bool     `json:"active"`
	Core       bool     `json:"core"`
	Fact       bool     `json:"fact"`
	UpdatedMS  int64    `json:"updated_ms"`
}

// BotMemoryPending is one candidate waiting for the person's approval.
type BotMemoryPending struct {
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	Kind      string `json:"kind"`
	Body      string `json:"body"`
	CreatedMS int64  `json:"created_ms"`
}

// BotMemoryResult is bot.memory's reply.
type BotMemoryResult struct {
	ProjectID  string               `json:"project_id"`
	Entries    []BotMemoryEntry     `json:"entries"`
	Goals      []BotGoal            `json:"goals"`
	Pending    []BotMemoryPending   `json:"pending"`
	Tombstones []BotMemoryTombstone `json:"tombstones"`
	Truncated  bool                 `json:"truncated,omitempty"`
}

type BotMemorySaved struct {
	ID string `json:"id"`
}

// BotMemoryTombstone is one deletion record. Body carries the reason the
// record was deleted.
type BotMemoryTombstone struct {
	ProjectID string `json:"project_id,omitempty"`
	BotID     string `json:"bot_id,omitempty"`
	Scope     string `json:"scope,omitempty"`
	ID        string `json:"id"`
	Body      string `json:"body"`
	DeletedMS int64  `json:"deleted_ms"`
}

// BotOwnerResult is bot.owner's reply: the project and its owner after the
// write, both empty when the assignment was cleared.
type BotOwnerResult struct {
	ProjectID string `json:"project_id"`
	HomeID    string `json:"home_id,omitempty"`
	BotID     string `json:"bot_id,omitempty"`
}

// BotRenameResult is bot.rename's reply: the bot chat that was renamed and the
// name both the bot record and the chat title now carry.
type BotRenameResult struct {
	ChatID string `json:"chat_id"`
	Name   string `json:"name"`
}

// BotRenamer is implemented by a Backend that can rename a project's bot.
// It is optional so a read-only backend (or an older fixture) still answers
// unsupported without failing to compile.
type BotRenamer interface {
	RenameBot(chatID, name string) (BotRenameResult, error)
}

// CertificateFingerprint returns the lowercase hex SHA-256 of the certificate
// DER bytes, as carried in the pairing URI.
func CertificateFingerprint(certPEM []byte) (string, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		return "", errors.New("remote: no certificate PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("remote: parse certificate: %w", err)
	}
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:]), nil
}

// ChatActivity is one thing a chat has running or planned. It replaces the
// separate loop, todo and subagent records: they differed in tool, not in
// kind, and splitting them hid background commands and host workers.
type ChatActivity struct {
	ID          string    `json:"id"` // TaskStop's task_id, tool_use_id, cron id or terminal address
	Kind        string    `json:"kind"`
	Tool        string    `json:"tool"`
	Status      string    `json:"status"`
	Source      string    `json:"source"`
	Engine      string    `json:"engine,omitempty"`
	Title       string    `json:"title"`
	Detail      string    `json:"detail,omitempty"`
	Schedule    string    `json:"schedule,omitempty"`
	Recurring   bool      `json:"recurring,omitempty"`
	Durable     bool      `json:"durable,omitempty"`
	CreatedAtMs int64     `json:"created_at_ms,omitempty"`
	ExpiresAtMs int64     `json:"expires_at_ms,omitempty"`
	Stop        *ChatStop `json:"stop,omitempty"`
}

// ChatAgentStatus is the host's in-memory projection of one chat's
// activities. Activities is never nil on the wire; empty means nothing is
// running or planned and clients hide the chip entirely.
type ChatAgentStatus struct {
	ChatID     string         `json:"chat_id"`
	Version    uint64         `json:"version,omitempty"`
	Activities []ChatActivity `json:"activities"`
}

// ChatAttachmentRef is one non-image file carried by a chat row. The bytes
// live in the blob store and can be paged through blob.get.
type ChatAttachmentRef struct {
	Index     int    `json:"index,omitempty"`
	BlobID    string `json:"blob_id"`
	Name      string `json:"name"`
	MediaType string `json:"media_type,omitempty"`
	Size      int64  `json:"size,omitempty"`
}

// ChatAttachmentUpload is one non-image file attached to chat.send. The
// client uploads the original bytes through blob.put first and sends only the
// content address plus display metadata.
type ChatAttachmentUpload struct {
	BlobID    string `json:"blob_id"`
	Name      string `json:"name"`
	MediaType string `json:"media_type,omitempty"`
	Size      int64  `json:"size,omitempty"`
}

// ChatBtwState is the host's in-memory projection of one chat's ephemeral /btw
// side session. Turns is never nil on the wire.
type ChatBtwState struct {
	ChatID  string        `json:"chat_id"`
	Version uint64        `json:"version,omitempty"`
	Open    bool          `json:"open"`
	Working bool          `json:"working"`
	Error   string        `json:"error,omitempty"`
	Turns   []ChatBtwTurn `json:"turns"`
}

// ChatBtwTurn is one question/answer turn inside a chat's ephemeral /btw
// floating side session. It lives only in memory on the host.
type ChatBtwTurn struct {
	ID       string   `json:"id"`
	Question string   `json:"question"`
	Answer   string   `json:"answer,omitempty"`
	Tools    []string `json:"tools,omitempty"`
	Working  bool     `json:"working"`
	Error    string   `json:"error,omitempty"`
}

// ChatCommand is one slash command the chat's sidecar reported. It mirrors
// claude.SlashCommand field for field, so the host projects a command list
// without a second shape.
type ChatCommand struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	ArgumentHint string   `json:"argument_hint"`
	Aliases      []string `json:"aliases,omitempty"`
	Builtin      bool     `json:"builtin,omitempty"`
}

// ChatCommandsResult is one chat's slash-command discovery state. Commands is
// the authoritative list once Loaded is true and carries the last good cache
// before that. Error is the host's readable load failure; Loaded is false
// while the host's sidecar is still being asked. Revision moves whenever the
// host re-scopes or refreshes discovery, so a client can drop an event that
// describes an older attempt.
type ChatCommandsResult struct {
	Commands []ChatCommand `json:"commands"`
	Loaded   bool          `json:"loaded"`
	Error    string        `json:"error,omitempty"`
	Revision uint64        `json:"revision"`
}

// ChatFileRef is a tool-observed or structured file change carried over the
// live wire. It mirrors localstore's chatFileRefJSON schema.
type ChatFileRef struct {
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

// ChatFileResult is one file, directory, image, or candidate list fetched by
// chat.file for a chat link reference.
type ChatFileResult struct {
	Path           string      `json:"path"`
	Dir            bool        `json:"dir,omitempty"`
	Entries        []FileEntry `json:"entries,omitempty"`
	Size           int64       `json:"size,omitempty"`
	Binary         bool        `json:"binary,omitempty"`
	Truncated      bool        `json:"truncated,omitempty"`
	Text           string      `json:"text,omitempty"`
	ImageMediaType string      `json:"image_media_type,omitempty"`
	ImageWidth     int         `json:"image_width,omitempty"`
	ImageHeight    int         `json:"image_height,omitempty"`
	ImageData      []byte      `json:"image_data,omitempty"`
	Candidates     []string    `json:"candidates,omitempty"`
	Notice         string      `json:"notice,omitempty"`
}

// ChatImageRef is one fetchable picture of a chat row. Index is the position
// the request must echo: a person's attachment index, or the row's
// Markdown-image order for an assistant message.
type ChatImageRef struct {
	Index     int    `json:"index"`
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
}

// ChatImageResult is one picture fetched by chat.image. Data is raw image
// bytes; encoding/json renders it as base64.
type ChatImageResult struct {
	MediaType string `json:"media_type"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Data      []byte `json:"data"`
}

// ChatImageUpload is one picture attached to chat.send. New clients send a
// BlobID after uploading the bytes through blob.put; Data is the legacy
// inline form, which encoding/json renders as base64. Exactly one is set.
type ChatImageUpload struct {
	BlobID    string `json:"blob_id,omitempty"`
	Name      string `json:"name,omitempty"`
	MediaType string `json:"media_type"`
	Data      []byte `json:"data,omitempty"`
}

// ChatItem is one transcript row.
type ChatItem struct {
	ID          string `json:"id"`
	ReplyTo     string `json:"reply_to,omitempty"`
	Kind        string `json:"kind"`
	Text        string `json:"text"`
	RunID       string `json:"run_id"`
	ToolName    string `json:"tool_name"`
	ToolDetail  string `json:"tool_detail"`
	ToolSummary string `json:"tool_summary"`
	// ToolInput is the call's full raw input, so a client can show the
	// actual arguments when the row is expanded instead of only the
	// collapsed detail line.
	ToolInput       json.RawMessage `json:"tool_input,omitempty"`
	Files           []ChatFileRef   `json:"files,omitempty"`
	ToolDone        bool            `json:"tool_done"`
	ToolOK          bool            `json:"tool_ok"`
	ToolUnknown     bool            `json:"tool_unknown"`
	PermissionID    int             `json:"permission_id"`
	PermissionState string          `json:"permission_state"`
	PermissionNote  string          `json:"permission_note"`
	PermissionError string          `json:"permission_error"`
	// Questions turns a permission row into an AskUserQuestion card. Such a
	// row is answered through chat.answer_question, never approval.resolve.
	Questions []ChatQuestion `json:"questions,omitempty"`
	// QuestionAnswers carries what the person chose once the card settled,
	// keyed by the question text.
	QuestionAnswers map[string]string `json:"question_answers,omitempty"`
	HasImages       bool              `json:"has_images"`
	// IsErr marks a notice that reports a failure, so a client still knows
	// the chat needs the person once the turn is over. It is additive: older
	// clients ignore it and older hosts omit it.
	IsErr bool `json:"is_err,omitempty"`
	// Images names the pictures this row can serve through chat.image. The
	// bytes never travel in a snapshot or delta.
	Images []ChatImageRef `json:"images,omitempty"`
	// HasAttachments says the row carries non-image file references.
	HasAttachments bool `json:"has_attachments,omitempty"`
	// Attachments names the original files stored in the blob store.
	Attachments []ChatAttachmentRef `json:"attachments,omitempty"`
	// ExecState is the host-owned item.exec state for a person's row. The
	// phone shows it as 排队中/等待附件/运行中/完成/失败/已中断.
	ExecState   string `json:"exec_state,omitempty"`
	ExecAttempt int    `json:"exec_attempt,omitempty"`
	ExecError   string `json:"exec_error,omitempty"`
}

// ChatPresentation is one client's change to the fields a chat row shows. A nil
// field stays as it is. The caller sends intent, never a stamp: the host owns
// the archive time, and the policy that decides whether it may move, so every
// device refuses for the same reasons the desktop does.
type ChatPresentation struct {
	Title    *string `json:"title,omitempty"`
	Archived *bool   `json:"archived,omitempty"`
}

type ChatPrompt struct {
	ItemID   string `json:"item_id"`
	Tool     string `json:"tool"`
	Question bool   `json:"question,omitempty"`
}

// ChatQuestion is one AskUserQuestion question as the phone renders it.
// Question is both the prompt and the key of the answer map.
type ChatQuestion struct {
	Header      string               `json:"header"`
	Question    string               `json:"question"`
	MultiSelect bool                 `json:"multi_select"`
	Options     []ChatQuestionOption `json:"options"`
}

// ChatQuestionOption is one choice in a ChatQuestion.
type ChatQuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type ChatReplyAttention struct {
	Kind    string `json:"kind"`
	ItemID  string `json:"item_id"`
	Summary string `json:"summary"`
}

// ChatSettings is the projection of a chat's model, reasoning effort and
// permission mode. It is cheap to build so Publish can compare one every
// tick. Models always starts with the default choice whose value is empty.
type ChatSettings struct {
	Engine     string               `json:"engine,omitempty"`
	EngineName string               `json:"engine_name,omitempty"`
	Engines    []ChatSettingsChoice `json:"engines,omitempty"`
	Model      string               `json:"model"`
	ModelName  string               `json:"model_name"`

	// EffectiveModel is the model the engine runs right now, which is not the
	// selection while a switch is pending and is the catalog's default row
	// when the selection is empty. A client shows this one, because it is what
	// the next turn actually uses.
	EffectiveModel string `json:"effective_model,omitempty"`

	// DefaultModel is the row the engine picks when no model is named. A client
	// remembers it per host and engine, so a chat it opened in this window -- one
	// the host has no row for yet -- can still name the model it will run.
	DefaultModel string `json:"default_model,omitempty"`

	ModelsLoaded  bool                 `json:"models_loaded"`
	Models        []ChatSettingsChoice `json:"models"`
	Effort        string               `json:"effort"`
	EffortName    string               `json:"effort_name"`
	Efforts       []ChatSettingsChoice `json:"efforts"`
	Mode          string               `json:"mode"`
	ModeName      string               `json:"mode_name"`
	Modes         []ChatSettingsMode   `json:"modes"`
	ModelPending  bool                 `json:"model_pending"`
	ModelError    string               `json:"model_error"`
	EffortPending bool                 `json:"effort_pending"`
	EffortError   string               `json:"effort_error"`
	ModePending   bool                 `json:"mode_pending"`
	ModeError     string               `json:"mode_error"`
}

// ChatSettingsChoice is one selectable value of a chat setting.
type ChatSettingsChoice struct {
	Value string `json:"value"`
	Name  string `json:"name"`
}

// ChatSettingsMode is one permission mode with its one-line explanation.
type ChatSettingsMode struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// ChatSnapshot is the projection of one open chat. At most the last 200 items
// are included; Truncated says that older items were left out.
type ChatSnapshot struct {
	Version   uint64     `json:"version"`
	Items     []ChatItem `json:"items"`
	Truncated bool       `json:"truncated"`
	// ObservedRepo/ObservedWorktree name the checkout this chat's agent
	// most recently wrote in, as decided by the host that owns the files
	// (empty repo means none observed yet). ObservedRev increases every
	// time the pair changes, so a client can tell a manual override from
	// a fresh agent move. Additive: older hosts omit them.
	ObservedRepo     string `json:"observed_repo,omitempty"`
	ObservedWorktree string `json:"observed_worktree,omitempty"`
	ObservedRev      uint64 `json:"observed_rev,omitempty"`
}

// ChatStop says how to end an activity: natively, by instructing the engine
// to call Tool with ID, or by killing the hc terminal named by ID.
type ChatStop struct {
	Tool string `json:"tool"` // TaskStop / CronDelete / manage_task / hc
	ID   string `json:"id"`
}

// RemoteChatSummary is one row in the mobile chat list.
type RemoteChatSummary struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	ProjectID     string `json:"project_id"`
	ProjectName   string `json:"project_name"`
	UpdatedMS     int64  `json:"updated_ms"`
	Preview       string `json:"preview"`
	Status        string `json:"status"`
	NeedsApproval bool   `json:"needs_approval"`
	// TurnRunning marks a chat whose own turn the host is executing right
	// now, whoever sent the message. It is the stop control's signal: worker
	// activity also reads as Status "running", but cannot be interrupted as a
	// chat turn. Nil on a host that predates the field; clients then fall
	// back to Status.
	TurnRunning *bool `json:"turn_running,omitempty"`
	// CompletedTurnID identifies the last successful turn that left the chat idle.
	CompletedTurnID string `json:"completed_turn_id,omitempty"`
	// NeedsAnswer marks a pending permission row that asks structured
	// questions, so the phone can say “需要你回答” instead of “待审批”.
	// It is additive: older clients ignore it and older servers omit it.
	NeedsAnswer bool `json:"needs_answer,omitempty"`
	// Unread marks a chat whose newest turn finished without an explicit read
	// on any client. The host owns this bit so reading on one device clears
	// the dot everywhere.
	Unread bool `json:"unread,omitempty"`
	// Hibernated marks a chat with no engine process resident while it sat
	// idle: the process is gone and the next turn starts it again. It is
	// additive, so an older client ignores it and an older host omits it,
	// which reads as a warm engine.
	Hibernated     bool                `json:"hibernated,omitempty"`
	ReplyAttention *ChatReplyAttention `json:"reply_attention,omitempty"`
	Prompts        []ChatPrompt        `json:"prompts,omitempty"`
	RunIDs         []string            `json:"run_ids"`
	// ArchivedAt is the chat's archive stamp in milliseconds, 0 for a chat in
	// the ordinary lists. The host owns it, the way it owns Unread: archiving
	// on one device hides the chat on every device, and the phone's archive
	// page is the same list the desktop's is. Nil on a host that predates the
	// field — that host also keeps archived chats out of the frame — so a
	// client falls back to the state it remembers.
	ArchivedAt *int64 `json:"archived_at,omitempty"`
	// Role is the chat's role: user, bot or work. It is additive: an older
	// client ignores it, and an older host omits it, which reads as a user
	// chat exactly as an unstored role does on the desktop.
	Role string `json:"role,omitempty"`
	// BotID names the project bot a bot or work chat belongs to. It is empty
	// for a user chat and for a host that predates the field.
	BotID string `json:"bot_id,omitempty"`
	// ParentChat is the bot chat a work chat was opened from, so a phone with
	// several bots of the same name can tell which one opened it.
	ParentChat string `json:"parent_chat,omitempty"`
	HostID     string `json:"hostID,omitempty"`
}

// DecodeSyncMessagesZstd decompresses a zstd-encoded sync message batch and
// unmarshals it into localsync.Message frames.
func DecodeSyncMessagesZstd(compressed []byte) ([]localsync.Message, error) {
	if len(compressed) == 0 {
		return []localsync.Message{}, nil
	}
	if len(compressed) > MaxFrameSize {
		return nil, fmt.Errorf("remote: compressed sync payload is %d bytes, max %d", len(compressed), MaxFrameSize)
	}
	_, dec, err := SyncZstdCodec()
	if err != nil {
		return nil, fmt.Errorf("remote: init sync zstd decoder: %w", err)
	}
	plain, err := dec.DecodeAll(compressed, nil)
	if err != nil {
		return nil, fmt.Errorf("remote: decompress sync messages: %w", err)
	}
	if len(plain) > SyncZstdMaxDecompressedBytes {
		return nil, fmt.Errorf("remote: decompressed sync payload is %d bytes, max %d", len(plain), SyncZstdMaxDecompressedBytes)
	}
	var messages []localsync.Message
	if err := json.Unmarshal(plain, &messages); err != nil {
		return nil, fmt.Errorf("remote: decode decompressed sync messages: %w", err)
	}
	if messages == nil {
		messages = []localsync.Message{}
	}
	return messages, nil
}

// EncodeSyncMessagesZstd marshals messages to JSON and compresses them with
// zstd when doing so shrinks the wire representation (accounting for base64
// expansion in JSON) and fits within SyncZstdMaxCompressedBytes.
func EncodeSyncMessagesZstd(messages []localsync.Message) ([]byte, bool, error) {
	if len(messages) == 0 {
		return nil, false, nil
	}
	raw, err := json.Marshal(messages)
	if err != nil {
		return nil, false, fmt.Errorf("remote: marshal sync messages: %w", err)
	}
	if len(raw) < SyncZstdMinBytes {
		return nil, false, nil
	}
	enc, _, err := SyncZstdCodec()
	if err != nil {
		return nil, false, fmt.Errorf("remote: init sync zstd encoder: %w", err)
	}
	compressed := enc.EncodeAll(raw, make([]byte, 0, len(raw)/4))
	if len(compressed) > SyncZstdMaxCompressedBytes {
		return nil, false, nil
	}
	// encoding/json base64-encodes []byte (~4/3 expansion); only use zstd when
	// the base64 wire form is actually smaller than plain JSON.
	base64Len := ((len(compressed) + 2) / 3) * 4
	if base64Len >= len(raw) {
		return nil, false, nil
	}
	return compressed, true, nil
}

var ErrTunnelNeedsDirect = errors.New("remote: preview tunnel needs a direct connection")

// RemoteEvent is one server-pushed message. Data is the event's JSON payload;
// Binary is set for binary events such as computer.frame, where Data holds
// the JSON header and Binary the raw picture bytes.
type RemoteEvent struct {
	Name   string
	Data   json.RawMessage
	Binary []byte
}

// GenerateCertificate creates a self-signed ECDSA P-256 certificate for the
// mobile listener. The phone pins its SHA-256 fingerprint instead of relying
// on a public trust chain.
func GenerateCertificate() (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	template := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "jijm"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"jijm"},
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM, nil
}

// GenerateRelayHostKey returns a fresh 32-byte host key as raw base64url.
func GenerateRelayHostKey() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf[:]), nil
}

// GenerateRelayRoom returns a fresh 16-byte room id as 32 lowercase hex.
func GenerateRelayRoom() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

type LocalMobileDevice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	LastSeen int64  `json:"last_seen"`
}

type LocalMobileRequest struct {
	Action   string `json:"action"`
	Enabled  *bool  `json:"enabled,omitempty"`
	Port     int    `json:"port,omitempty"`
	URL      string `json:"url,omitempty"`
	DeviceID string `json:"device_id,omitempty"`
	Name     string `json:"name,omitempty"`
}

type LocalMobileResult struct {
	State    LocalMobileState `json:"state"`
	DeviceID string           `json:"device_id,omitempty"`
	URI      string           `json:"uri,omitempty"`
	Error    string           `json:"error,omitempty"`
}

type LocalMobileState struct {
	Enabled        bool                `json:"enabled"`
	Port           int                 `json:"port"`
	Listening      bool                `json:"listening"`
	Hosts          []string            `json:"hosts,omitempty"`
	Connected      int                 `json:"connected"`
	Error          string              `json:"error,omitempty"`
	Devices        []LocalMobileDevice `json:"devices,omitempty"`
	RelayEnabled   bool                `json:"relay_enabled"`
	RelayURL       string              `json:"relay_url,omitempty"`
	RelayRoom      string              `json:"relay_room,omitempty"`
	RelayConnected bool                `json:"relay_connected"`
	RelayError     string              `json:"relay_error,omitempty"`
}

// NewChatParams carries client-supplied metadata for creating or idempotently
// adopting a chat row. Empty ChatID lets the host generate an id.
type NewChatParams struct {
	ProjectID string
	ChatID    string
	Title     string
	AutoTitle *bool
	Settings  *NewChatSettings
}

// NewChatSettings carries the settings the creator already holds for a chat.
// Nil fields keep the host's defaults; an empty string is an explicit choice
// (Claude Code, Default model, Inherit effort), so a chat created from a
// local draft keeps what was chosen before the host knew the chat.
type NewChatSettings struct {
	Engine *string `json:"engine,omitempty"`
	Model  *string `json:"model,omitempty"`
	Effort *string `json:"effort,omitempty"`
	Mode   *string `json:"mode,omitempty"`
}

// ProjectBotSummary is one bot record as the phone lists it.
type ProjectBotSummary struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// ProjectSummary is one project in the mobile project picker.
type ProjectSummary struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Machine string `json:"machine"`
	Path    string `json:"path"`
	HostID  string `json:"hostID,omitempty"`
	// BotHome marks a standalone bot's storage namespace: it has no working
	// directory and the phone lists it under Bots, not under projects. The
	// ownership fields are sent on every frame (an empty value is a real
	// clear), so a cached phone copy cannot keep a stale owner.
	BotHome     bool   `json:"bot_home"`
	OwnerHomeID string `json:"owner_home_id"`
	OwnerBotID  string `json:"owner_bot_id"`
	// Bots is the project's bot records, so the phone can list a standalone
	// bot before its first chat has ever been opened. An empty list means no
	// records; the field is never omitted.
	Bots []ProjectBotSummary `json:"bots"`
}

// ProtocolError is an error response from the host, carrying the wire code
// the phone uses (bad_request, unknown_chat, workspace_mismatch, ...).
type ProtocolError struct {
	Code    string
	Message string
}

const RelayCandidateAddr = "relay"

// RunSummary is one hc worker run.
type RunSummary struct {
	ID         string `json:"id"`
	Terminal   string `json:"terminal"`
	Kind       string `json:"kind"`
	ProjectID  string `json:"project_id"`
	ChatID     string `json:"chat_id"`
	Host       string `json:"host"`
	Name       string `json:"name"`
	Cwd        string `json:"cwd"`
	State      string `json:"state"`
	Status     string `json:"status"`
	StatusKind string `json:"status_kind"`
	StatusMsg  string `json:"status_msg"`
	Turn       int    `json:"turn"`
	CreatedMS  int64  `json:"created_ms"`
	FinishedMS int64  `json:"finished_ms"`
}

// SSHLogsPort is the ssh resource store the ssh.* methods need. The
// composition root injects the internal/sshlogs implementation; a nil
// port answers those methods as not configured.
type SSHLogsPort interface {
	List(filename, project string) (map[string]SSHResource, error)
	Save(filename, project, id, password string, resource SSHResource) error
	Delete(filename, project, id string) error
	ProbeFingerprint(ctx context.Context, address, user string) (string, error)
	TestDocker(ctx context.Context, filename, project, id string) ([]SSHContainer, error)
	TestSource(ctx context.Context, filename, project, id, source string) error
	Recent(filename, project, target string) ([]SSHLogsAuditEntry, error)
}

// ServerHello is what the host announced in its hello event. HostAPI and
// Domains are the host interface contract: a host that predates them leaves
// both zero, which the client reads as "older than this build requires".
type ServerHello struct {
	ServerVersion string `json:"server_version"`
	HostAPI       int    `json:"host_api"`
	Domains       uint32 `json:"domains"`
	ChatRestart   *bool  `json:"chat_restart"`
	// SyncEpoch identifies the host process. A client echoes it with a cached
	// chat version to resume with a delta; a different epoch means the host
	// restarted and the version numbering no longer applies.
	SyncEpoch  string                `json:"sync_epoch"`
	ScreenCast *ScreenCastCapability `json:"screen_cast,omitempty"`
}

// ShellAttachResult is shell.attach's reply: the size the host's shell screen
// is drawn at, which the client's terminal takes before it reads the frames.
// A host that cannot stream its shell answers unsupported; a same-version
// client shows that reason instead of falling back to text.
type ShellAttachResult struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

// ShellFrame is one shell.frame event: the VT sequences that bring the
// client's terminal from the frames before to what the host shows now, with
// the size they were drawn at. Data is raw bytes, so encoding/json renders it
// as base64. A frame larger than MaxShellFrameBytes (a client starting over
// onto a long scrollback) arrives as consecutive events whose Data the
// client's terminal reads as one stream.
type ShellFrame struct {
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
	Data []byte `json:"data"`
	AtMS int64  `json:"at_ms"`
	// RunID names the run a terminal.frame belongs to, so a connection with
	// more than one attached screen routes each frame. It is empty for the
	// personal shell's shell.frame.
	RunID string `json:"run_id,omitempty"`
	// Closed ends the client's screen: the run's terminal ended, with its
	// exit code when the host knows one. A frame carrying data and Closed
	// together delivers the last screen and the end in one event.
	Closed   bool   `json:"closed,omitempty"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Error    string `json:"error,omitempty"`
}

// ShellStatusResult is the personal shell's state projection. State is one of
// none, starting, connected, reconnecting, exited or failed. Status is the
// desktop drawer's human-readable sentence, in its own language. Running is
// true only when the shell accepts input, which is exactly the connected
// phase.
type ShellStatusResult struct {
	State   string `json:"state"`
	Status  string `json:"status"`
	Host    string `json:"host"`
	Cwd     string `json:"cwd"`
	Running bool   `json:"running"`
}

// ShellTextResult is ShellStatusResult plus the shell screen's plain text and
// the time it was read. Text comes from the desktop emulator's Text(), so it
// carries no escape sequences; it is capped at MaxShellTextBytes, keeping the
// tail.
type ShellTextResult struct {
	ShellStatusResult
	Text string `json:"text"`
	AtMS int64  `json:"at_ms"`
}

// RemoteSnapshot is the desktop state a mobile client sees.
type RemoteSnapshot struct {
	Version  uint64              `json:"version"`
	Chats    []RemoteChatSummary `json:"chats"`
	Runs     []RunSummary        `json:"runs"`
	Projects []ProjectSummary    `json:"projects"`
}

// SyncResult is one page of a sync reply. Messages is the page; More says the
// connection still holds a queued tail, which the client drains by sending a
// sync request with an empty messages array. The tail is per connection and
// in order, so the concatenation of every page is the backend's logical reply.
type SyncResult struct {
	Messages     []localsync.Message `json:"messages"`
	MessagesZstd []byte              `json:"messages_zstd,omitempty"`
	More         bool                `json:"more"`
	// SyncEpoch is the host's current document sync epoch. A client stamps it
	// on its sync messages; a batch built under an older epoch is refused.
	// Older clients ignore the field.
	SyncEpoch string `json:"sync_epoch,omitempty"`
}

// TerminalText is the latest cached terminal projection for a run. Address is
// the hc address used by the desktop app and is never sent in events; the
// terminal.watch result reports it instead.
type TerminalText struct {
	Text     string `json:"text"`
	Complete bool   `json:"complete"`
	AtMS     int64  `json:"at_ms"`
	Address  string `json:"-"`
}

// ValidRelayRoom reports whether room is the 32-character lowercase hex id
// the relay protocol uses (16 random bytes).
func ValidRelayRoom(room string) bool {
	if len(room) != 32 || room != strings.ToLower(room) {
		return false
	}
	b, err := hex.DecodeString(room)
	return err == nil && len(b) == 16
}

func (e *ProtocolError) Error() string {
	if e == nil {
		return "remote: protocol error"
	}
	if e.Message == "" {
		return "remote: " + e.Code
	}
	return fmt.Sprintf("remote: %s: %s", e.Code, e.Message)
}

// ErrorCode names the wire code, so a host implementation can map a shared
// sentinel back without importing this package.
func (e *ProtocolError) ErrorCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}

func (r LocalMobileResult) Err() error {
	if r.Error == "" {
		return nil
	}
	return errors.New(r.Error)
}

// Device is one paired phone. PSK never leaves the desktop except inside the
// pairing URI; JSON uses raw base64url for it.
type Device struct {
	ID       string
	Name     string
	PSK      []byte
	PairedAt int64
	LastSeen int64
}

type deviceJSON struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	PSK      string `json:"psk"`
	PairedAt int64  `json:"paired_at"`
	LastSeen int64  `json:"last_seen"`
}

func (d Device) MarshalJSON() ([]byte, error) {
	return json.Marshal(deviceJSON{
		ID:       d.ID,
		Name:     d.Name,
		PSK:      base64.RawURLEncoding.EncodeToString(d.PSK),
		PairedAt: d.PairedAt,
		LastSeen: d.LastSeen,
	})
}

func (d *Device) UnmarshalJSON(data []byte) error {
	var v deviceJSON
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	psk, err := base64.RawURLEncoding.DecodeString(v.PSK)
	if err != nil {
		return fmt.Errorf("remote: decode device psk: %w", err)
	}
	*d = Device{ID: v.ID, Name: v.Name, PSK: psk, PairedAt: v.PairedAt, LastSeen: v.LastSeen}
	return nil
}

// NewDevice creates a device id and a random 32-byte PSK.
func NewDevice(name string) (Device, error) {
	psk := make([]byte, PSKSize)
	if _, err := rand.Read(psk); err != nil {
		return Device{}, err
	}
	id, err := newDeviceID()
	if err != nil {
		return Device{}, err
	}
	return Device{ID: id, Name: name, PSK: psk, PairedAt: time.Now().UnixMilli()}, nil
}

// newDeviceID returns a random RFC 4122 version 4 UUID.
func newDeviceID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// Pairing is the content of a jijm://pair URI.
//
// Relay and Room name an optional WSS relay endpoint. When Relay is set the
// phone may connect through it, and Hosts may be empty; when both are empty
// the URI is exactly the direct-only link it has always been.
//
// WorkspaceID, HostID and HostKind are the optional M5 identity: the
// workspace document the phone joins, this host's document id and its role.
// They travel together. A link without any of them is an old link and still
// parses. Hosts stays the transport address list; HostID is never one of
// those addresses.
type Pairing struct {
	Version         int      `json:"version"`
	DeviceID        string   `json:"device_id"`
	DeviceName      string   `json:"device_name"`
	CertFingerprint string   `json:"cert_fingerprint"`
	PSK             []byte   `json:"psk"`
	Port            int      `json:"port"`
	Hosts           []string `json:"hosts,omitempty"`
	Relay           string   `json:"relay,omitempty"`
	Room            string   `json:"room,omitempty"`
	WorkspaceID     string   `json:"workspace,omitempty"`
	HostID          string   `json:"host,omitempty"`
	HostKind        string   `json:"kind,omitempty"`
	HostName        string   `json:"host_name,omitempty"`
}

func ValidatePairing(p Pairing) error {
	if p.Version != ProtocolVersion {
		return fmt.Errorf("remote: unsupported pairing version %d", p.Version)
	}
	if p.DeviceID == "" {
		return errors.New("remote: pairing has no device id")
	}
	if len(p.HostName) > 255 {
		return errors.New("remote: pairing host name is too long")
	}
	if len(p.PSK) != PSKSize {
		return fmt.Errorf("remote: pairing psk is %d bytes, want %d", len(p.PSK), PSKSize)
	}
	if p.Port < MinPort || p.Port > MaxPort {
		return fmt.Errorf("remote: pairing port %d out of range", p.Port)
	}
	if !ValidFingerprint(p.CertFingerprint) {
		return errors.New("remote: pairing fingerprint is not a sha-256 hex digest")
	}
	if p.Relay == "" && p.Room != "" {
		return errors.New("remote: pairing has a relay room without a relay")
	}
	if p.Relay != "" {
		if err := ValidateRelayBase(p.Relay); err != nil {
			return err
		}
		if !ValidRelayRoom(p.Room) {
			return errors.New("remote: pairing relay room must be 32 lowercase hex characters")
		}
	}
	if len(p.Hosts) == 0 && p.Relay == "" {
		return errors.New("remote: pairing has no hosts")
	}
	for _, host := range p.Hosts {
		if strings.TrimSpace(host) == "" {
			return errors.New("remote: pairing has an empty host")
		}
	}
	identity := p.WorkspaceID != "" || p.HostID != "" || p.HostKind != ""
	if identity {
		if p.WorkspaceID == "" {
			return errors.New("remote: pairing identity has no workspace id")
		}
		if p.HostID == "" {
			return errors.New("remote: pairing identity has no host id")
		}
		if p.HostKind == "" {
			return errors.New("remote: pairing identity has no host kind")
		}
		if !pairingHostKinds[p.HostKind] {
			return fmt.Errorf("remote: pairing host kind %q is not macos, linux or vps", p.HostKind)
		}
	}
	return nil
}

// canonicalRelayBase renders a relay base in the form a pairing link
// carries: the phone's transport is a WebSocket, so https becomes wss and
// http becomes ws (the loopback fixture). The desktop setting stays https;
// only the link and the parsed pairing model are canonical. A value that
// does not parse is returned unchanged for validation to reject.
func CanonicalRelayBase(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "wss":
		u.Scheme = "wss"
	case "http", "ws":
		u.Scheme = "ws"
	default:
		return trimmed
	}
	return u.String()
}

// validateRelayBase accepts the URL forms a pairing may carry for a relay.
// Production settings only allow https (see mobileRelayConfig); ws:// and
// http:// exist for the loopback fixture the iOS smoke drives.
func ValidateRelayBase(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return errors.New("remote: pairing relay is not a valid URL")
	}
	switch u.Scheme {
	case "https", "wss", "http", "ws":
		return nil
	default:
		return fmt.Errorf("remote: pairing relay scheme %q is not supported", u.Scheme)
	}
}

func ValidFingerprint(fp string) bool {
	b, err := hex.DecodeString(fp)
	return err == nil && len(b) == sha256.Size
}

// isDocumentHostID reports whether a host-list value is a document host id
// rather than a transport address. The new link carries the id under both
// host_id and the first host value, so an older parser that only knows host
// still sees it; a 16-lowercase-hex value next to workspace/kind is the id.
// Old links have neither workspace nor kind, so their host values are always
// addresses.
func IsDocumentHostID(v string) bool {
	if len(v) != 16 {
		return false
	}
	for _, c := range v {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// PairingURI renders the pairing as jijm://pair?v=1&device_id=...&host=...
//
// host is the transport address list that phones have always dialed. When
// the pairing carries document identity, the host id is also the first host
// value and is repeated under host_id: a peer that only reads host (the
// pre-M5 shape) sees the id rather than needing a new key, and this parser
// uses host_id to keep the id out of the address list. workspace and kind
// are plain optional parameters.
func PairingURI(p Pairing) (string, error) {
	p.Relay = CanonicalRelayBase(p.Relay)
	if err := ValidatePairing(p); err != nil {
		return "", err
	}
	q := url.Values{}
	q.Set("v", strconv.Itoa(p.Version))
	q.Set("device_id", p.DeviceID)
	q.Set("name", base64.RawURLEncoding.EncodeToString([]byte(p.DeviceName)))
	if p.HostName != "" {
		q.Set("host_name", base64.RawURLEncoding.EncodeToString([]byte(p.HostName)))
	}
	q.Set("port", strconv.Itoa(p.Port))
	q.Set("fp", strings.ToLower(p.CertFingerprint))
	q.Set("psk", base64.RawURLEncoding.EncodeToString(p.PSK))
	if p.HostID != "" {
		// The identity-first host value lets a parser that only knows the
		// old host key find the host id, while host_id makes the split
		// unambiguous for this parser.
		q.Add("host", p.HostID)
		q.Set("host_id", p.HostID)
	}
	for _, host := range p.Hosts {
		q.Add("host", host)
	}
	if p.WorkspaceID != "" {
		q.Set("workspace", p.WorkspaceID)
	}
	if p.HostKind != "" {
		q.Set("kind", p.HostKind)
	}
	if p.Relay != "" {
		q.Set("relay", p.Relay)
		q.Set("room", p.Room)
	}
	u := url.URL{Scheme: "jijm", Host: "pair", RawQuery: q.Encode()}
	return u.String(), nil
}

// ParsePairingURI parses and validates a jijm://pair URI.
func ParsePairingURI(raw string) (Pairing, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return Pairing{}, fmt.Errorf("remote: parse pairing uri: %w", err)
	}
	if u.Scheme != "jijm" || u.Host != "pair" {
		return Pairing{}, errors.New("remote: not a jijm pair uri")
	}
	q := u.Query()
	version, err := strconv.Atoi(q.Get("v"))
	if err != nil || version != ProtocolVersion {
		return Pairing{}, fmt.Errorf("remote: unsupported pairing version %q", q.Get("v"))
	}
	deviceID := q.Get("device_id")
	if deviceID == "" {
		return Pairing{}, errors.New("remote: pairing has no device id")
	}
	name, err := base64.RawURLEncoding.DecodeString(q.Get("name"))
	if err != nil {
		return Pairing{}, fmt.Errorf("remote: decode pairing name: %w", err)
	}
	hostName, err := base64.RawURLEncoding.DecodeString(q.Get("host_name"))
	if err != nil {
		return Pairing{}, fmt.Errorf("remote: decode pairing host name: %w", err)
	}
	port, err := strconv.Atoi(q.Get("port"))
	if err != nil {
		return Pairing{}, fmt.Errorf("remote: bad pairing port %q", q.Get("port"))
	}
	psk, err := base64.RawURLEncoding.DecodeString(q.Get("psk"))
	if err != nil {
		return Pairing{}, fmt.Errorf("remote: decode pairing psk: %w", err)
	}
	hosts := append([]string(nil), q["host"]...)
	workspaceID, hostID, hostKind := q.Get("workspace"), q.Get("host_id"), q.Get("kind")
	if q.Has("workspace") && workspaceID == "" {
		return Pairing{}, errors.New("remote: pairing has an empty workspace id")
	}
	if q.Has("host_id") && hostID == "" {
		return Pairing{}, errors.New("remote: pairing has an empty host id")
	}
	if q.Has("kind") && hostKind == "" {
		return Pairing{}, errors.New("remote: pairing has an empty host kind")
	}
	if hostID == "" && !q.Has("host_id") && (workspaceID != "" || hostKind != "") {
		// A link from a peer that only knows the contract's host parameter:
		// the document id is the one 16-hex host value, never an address.
		for i, host := range hosts {
			if !IsDocumentHostID(host) {
				continue
			}
			hostID = host
			hosts = append(hosts[:i], hosts[i+1:]...)
			break
		}
	}
	if hostID != "" {
		kept := hosts[:0]
		for _, host := range hosts {
			if host != hostID {
				kept = append(kept, host)
			}
		}
		hosts = kept
	}
	p := Pairing{
		Version:         version,
		DeviceID:        deviceID,
		DeviceName:      string(name),
		CertFingerprint: strings.ToLower(q.Get("fp")),
		PSK:             psk,
		Port:            port,
		Hosts:           hosts,
		Relay:           CanonicalRelayBase(q.Get("relay")),
		Room:            q.Get("room"),
		WorkspaceID:     workspaceID,
		HostID:          hostID,
		HostKind:        hostKind,
		HostName:        string(hostName),
	}
	if err := ValidatePairing(p); err != nil {
		return Pairing{}, err
	}
	return p, nil
}

type ScreenCastCapability struct {
	Available      bool     `json:"available"`
	CanControl     bool     `json:"can_control"`
	VirtualDisplay bool     `json:"virtual_display,omitempty"`
	Codecs         []string `json:"codecs,omitempty"`
	Reason         string   `json:"reason,omitempty"`
}

var botBoardGroupOrder = []string{
	botBoardGroupRunning,
	botBoardGroupWaiting,
	botBoardGroupDone,
	botBoardGroupAnomaly,
}

func SyncZstdCodec() (*zstd.Encoder, *zstd.Decoder, error) {
	syncZstdOnce.Do(func() {
		syncZstdEnc, syncZstdErr = zstd.NewWriter(nil,
			zstd.WithEncoderLevel(zstd.SpeedDefault),
			zstd.WithEncoderCRC(true),
		)
		if syncZstdErr != nil {
			return
		}
		syncZstdDec, syncZstdErr = zstd.NewReader(nil,
			zstd.WithDecoderMaxMemory(SyncZstdMaxDecompressedBytes),
		)
		if syncZstdErr != nil {
			syncZstdEnc.Close()
			syncZstdEnc = nil
		}
	})
	return syncZstdEnc, syncZstdDec, syncZstdErr
}

const (
	botBoardGroupRunning = "running"
	botBoardGroupWaiting = "waiting"
	botBoardGroupDone    = "done"
	botBoardGroupAnomaly = "anomaly"
)

// MaxFrameSize caps the ciphertext length of one encrypted frame. The
// length prefix counts ciphertext bytes, including the 16-byte tag.
const MaxFrameSize = 1 << 20

const (
	// ProtocolVersion is the pairing-link version. It stays 1: the PSK is
	// still the pairing credential.
	ProtocolVersion = 1
	// HandshakeVersion is the application-layer hello/welcome version that
	// both peers must announce. Version 2 adds one X25519 key pair per
	// connection to the PSK proof, so recorded traffic stays undecryptable
	// after the static PSK leaks. A peer that does not announce it is
	// rejected, never downgraded to v1.
	HandshakeVersion = 2
	DefaultPort      = 47800
	MinPort          = 1024
	MaxPort          = 65535
	PSKSize          = 32

	// PendingPairingTTL is how long a freshly created pairing stays valid.
	PendingPairingTTL = 10 * time.Minute
)

const (
	SyncZstdMaxDecompressedBytes = 16 << 20
	SyncZstdMinBytes             = 1024
	SyncZstdMaxCompressedBytes   = 512 << 10
)

var pairingHostKinds = map[string]bool{"macos": true, "linux": true, "vps": true}

var (
	syncZstdOnce sync.Once
	syncZstdEnc  *zstd.Encoder
	syncZstdDec  *zstd.Decoder
	syncZstdErr  error
)

var (
	ErrCertificatePin = errors.New("remote: certificate fingerprint mismatch")
	// ErrHandshake covers every post-TLS hello/welcome failure: an unknown
	// device, a wrong PSK, a malformed welcome or a replayed nonce.
	ErrHandshake = errors.New("remote: handshake failed")
	// ErrClientClosed is returned to calls waiting when the client is closed
	// intentionally.
	ErrClientClosed = errors.New("remote: client closed")
)

const (
	DirectionC2S = 0
	DirectionS2C = 1
	// MaxFrameSize caps the ciphertext length of one encrypted frame. The
	// length prefix counts ciphertext bytes, including the 16-byte tag.
)

const (
	ALPN = "jijm/1"
	// ServerVersion is reported in the hello event.
	// MaxChatImageBytes caps the raw bytes of one chat.image response. A
	// frame's base64 form expands by 4/3, so 720 KiB becomes 960 KiB, leaving
	// 64 KiB of the 1 MiB frame for the response envelope and AEAD tag.
	MaxChatImageBytes = 720 << 10
	// MaxChatImages caps how many pictures one chat.send may attach. The
	// phone's share sheet sends a handful at a time, and the desktop keeps
	// only in-memory attachments anyway.
	MaxChatImages = 4
	// MaxChatAttachments caps how many non-image files one chat.send may
	// reference. The bytes themselves travel separately through blob.put.
	MaxChatAttachments = 12
	// MaxChatUploadBytes caps the inline (legacy) decoded bytes of every
	// picture in one chat.send request. Blob references carry no bytes here.
	// Base64 expands by 4/3, so 720 KiB becomes 960 KiB, leaving 64 KiB of
	// the 1 MiB frame for the prompt text, request envelope and AEAD tag.
	MaxChatUploadBytes = MaxChatImageBytes
	// MaxShellInputBytes caps one shell.input's text. A command longer than
	// this is not something a person types on a phone keyboard, and the cap
	// keeps a hostile client from spraying a shell through one request.
	MaxShellInputBytes = 4 << 10
	// MaxShellTextBytes caps one shell event's text. The tail is kept: the
	// prompt and the newest output are what the phone mirrors.
	MaxShellTextBytes = 64 << 10
	// MaxShellFrameBytes caps one shell.frame event's VT data. A frame that
	// starts a client over carries the host's whole scrollback, so it is
	// split into as many consecutive events as it takes: base64 expands by
	// 4/3 and the sealed frame must stay under MaxFrameSize with room for
	// the event envelope. The client's terminal reads the events as one
	// byte stream, so a split changes nothing it shows.
	MaxShellFrameBytes = 192 << 10
	// MaxShellRawBytes caps one shell.raw or terminal.raw request's bytes. It
	// is the same budget as one shell.input: a client splits what it types or
	// pastes at this bound, and a hostile client cannot spray a shell faster
	// than shell.input lets it. The host's own Conn uses the same bound, so
	// the client never sends a chunk the host would refuse.
	MaxShellRawBytes = MaxTerminalRawBytes
	// MaxShellCols and MaxShellRows bound a size a client may ask the host's
	// screen to take, so a hostile client cannot make the host lay out an
	// absurd grid. They are the host Conn's own bounds.
	MaxShellCols = MaxTerminalCols
	MaxShellRows = MaxTerminalRows
	// MaxBlobBytes caps one attachment's total bytes. The host keeps durable
	// copies of a bound chat's pictures, and one phone screenshot is never
	// anywhere near this; the cap bounds one upload's assembly memory and one
	// hostile client's footprint (spec 8.2/8.4).
	MaxBlobBytes = 32 << 20
	// MaxBlobPutChunkBytes caps one blob.put chunk. 512 KiB raw becomes
	// 683 KiB in base64, which still fits MaxFrameSize after the request
	// envelope and AEAD tag (spec 8.3's chunk ceiling).
	MaxBlobPutChunkBytes = 512 << 10
	// MaxBlobGetBytes caps one blob.get page. 256 KiB raw becomes 341 KiB in
	// base64, so the response always fits one encrypted frame with room for
	// the envelope.
	MaxBlobGetBytes = 256 << 10
	// MaxBlobCheckIDs caps one blob.check's id list, so the request stays
	// small and the backend's in-memory scan is bounded.
	MaxBlobCheckIDs = 256
	// MaxFilesListEntries caps one files.list result. A larger directory
	// still answers with its first entries, dirs first and then by name,
	// without an error. The host package owns the bound, so a host-backed
	// read and the wire clamp agree.
	// MaxFilesReadBytes caps one files.read's text. A longer file is cut to
	// this many bytes and marked Truncated.
	// FilesBinarySampleBytes is how much of a file decides whether it is
	// binary: a NUL byte or invalid UTF-8 in this prefix means files.read
	// returns no text.
)

var (
	// ErrUnknownProject and ErrNotReady are shared with the host package:
	// a host-backed read and an older fixture answer resolve to the same
	// error, so a caller checks one sentinel.
	ErrBusy         = errors.New("busy")
	ErrStale        = errors.New("stale")
	ErrUnknownRun   = errors.New("unknown_run")
	ErrUnsupported  = errors.New("unsupported")
	ErrUnknownImage = errors.New("unknown_image")
	// ErrUnknownBlob means blob.get named bytes this host does not hold.
	ErrUnknownBlob = errors.New("unknown_blob")
	// ErrStorageFull maps the blob store's exhausted byte budget onto the
	// wire, so the client can say the host is full instead of failing
	// generically.
	ErrStorageFull = errors.New("storage_full")
	// ErrBlobInvalid means a blob id or page argument is malformed. It
	// travels as bad_request.
	ErrBlobInvalid = errors.New("invalid_blob_request")
	// ErrSyncBacklog means a sync reply left more queued bytes than one
	// connection may hold. It travels as sync_backlog instead of growing
	// memory at the client's pace.
	ErrSyncBacklog = errors.New("sync_backlog")
	// ErrFileInvalid means a files.list or files.read argument is malformed:
	// an absolute path, a ".." component, or a symlink whose resolved target
	// leaves the project root. It travels as bad_request. The shared host
	// package defines it, so a host-backed read and a legacy fixture answer
	// to the same check.
	// ErrFileNotRegular means files.read named a directory or another
	// non-regular file. It travels as file_not_regular so the client can
	// list the directory instead of reporting an error, as the local Files
	// panel does.
	// ErrGitRepoInvalid means a repo-aware git.status or git.diff named a
	// repository that is not one of the project's: a relative or escaping
	// path, a subdirectory of a repository, or a directory Git does not
	// report as the worktree toplevel. It travels as bad_request. The shared
	// host package defines it, so a host-backed read and a legacy fixture
	// answer to the same check.
	// ErrBotInvalid means a bot.rename named a chat that is not a bot chat,
	// or a name that is empty or longer than a bot name may be. It travels
	// as bad_request so the client shows the reason instead of retrying.
	ErrBotInvalid = errors.New("invalid_bot_rename")
	// ErrChatRefused means the chat may not change the way the caller asked
	// now: it is running, waiting for a person, a bot's own conversation, or a
	// worker run is live. It travels as chat_refused so the phone shows the
	// host's own reason instead of retrying or reporting "internal".
	ErrChatRefused = errors.New("chat_refused")
	// ErrChatTitleInvalid means a chat.presentation renamed a chat to an empty
	// or overlong title. It travels as bad_request.
	ErrChatTitleInvalid = errors.New("invalid_chat_title")
)

const (
	BotBoardRowsPerGroup = 100
	// BotGoalsMax caps one goals response.
	BotGoalsMax = 100
	// BotMemoryEntriesMax caps the entries one memory response carries.
	BotMemoryEntriesMax = 200
	// BotMemoryPendingMax and BotMemoryTombstonesMax bound the other lists.
	BotMemoryPendingMax    = 100
	BotMemoryTombstonesMax = 100
	// BotGoalPlanMax and BotGoalProgressMax bound one goal's lists.
	BotGoalPlanMax     = 50
	BotGoalProgressMax = 50
	// BotGoalLinksMax bounds a goal's linked chat and run ids.
	BotGoalLinksMax = 20
	// BotBodyMaxBytes is how much of one memory entry's body travels.
	BotBodyMaxBytes = 16 << 10
	// BotResultBudgetBytes is the encoded-response budget. It stays well
	// under MaxFrameSize so the response envelope and the AEAD tag always fit.
	BotResultBudgetBytes = 512 << 10
)

const (
	ChatActivityLoop = "loop" // a scheduled or recurring prompt
	ChatActivityTodo = "todo" // one item of the engine's plan
	ChatActivityTask = "task" // background command, monitor stream, subagent, hc worker
)

const (
	ChatActivityPending   = "pending" // a todo not started, a loop waiting
	ChatActivityRunning   = "running"
	ChatActivityDone      = "done"
	ChatActivityFailed    = "failed"
	ChatActivityCancelled = "cancelled"
)

const (
	ChatActivitySourceEngine = "engine"
	ChatActivitySourceHost   = "host"
)

// ErrRemoteUnknownChat is remote's own unknown-chat wire error, distinct
// from the host package's ErrUnknownChat.
var ErrRemoteUnknownChat = errors.New("unknown_chat")

// ServerVersion is reported in the hello event.
const ServerVersion = "dev"
