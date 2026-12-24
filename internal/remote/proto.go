package remote

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"

	"jijm/internal/core"
	"jijm/internal/localsync"
	"jijm/internal/model"
)

// Protocol constants shared with the iOS client.
const (
	// ALPN is the QUIC application protocol name.
	ALPN = "jijm/1"
	// ServerVersion is reported in the hello event.
	ServerVersion = "dev"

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
	MaxShellRawBytes = model.MaxTerminalRawBytes

	// MaxShellCols and MaxShellRows bound a size a client may ask the host's
	// screen to take, so a hostile client cannot make the host lay out an
	// absurd grid. They are the host Conn's own bounds.
	MaxShellCols = model.MaxTerminalCols
	MaxShellRows = model.MaxTerminalRows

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
	MaxFilesListEntries = model.MaxFilesListEntries

	// MaxFilesReadBytes caps one files.read's text. A longer file is cut to
	// this many bytes and marked Truncated.
	MaxFilesReadBytes = model.MaxFilesReadBytes

	// FilesBinarySampleBytes is how much of a file decides whether it is
	// binary: a NUL byte or invalid UTF-8 in this prefix means files.read
	// returns no text.
	FilesBinarySampleBytes = model.FilesBinarySampleBytes
)

// ErrorCodeFileNotRegular is the wire code for ErrFileNotRegular. The
// client turns it into a directory listing instead of an error, as the
// desktop's local Files panel does.
const ErrorCodeFileNotRegular = model.WireCodeFileNotRegular

// ValidDirListPath reports whether raw is an acceptable dir.list argument:
// empty (the host user's home) or an absolute path with no NUL bytes. The
// host resolves empty to its own home.
func ValidDirListPath(raw string) bool {
	return model.ValidDirListPath(raw)
}

// ValidBlobID accepts one blob id: a SHA-256 in lowercase hex. Nothing else
// ever names stored bytes, and anything else could escape the store
// directory.
func ValidBlobID(id string) bool { return core.IsHexID(id, 64) }

// Backend errors are translated to protocol error codes.
var (
	ErrUnknownChat = errors.New("unknown_chat")
	// ErrUnknownProject and ErrNotReady are shared with the host package:
	// a host-backed read and an older fixture answer resolve to the same
	// error, so a caller checks one sentinel.
	ErrUnknownProject = model.ErrUnknownProject
	ErrBusy           = errors.New("busy")
	ErrNotReady       = model.ErrNotReady
	ErrStale          = errors.New("stale")
	ErrUnknownRun     = errors.New("unknown_run")
	ErrUnsupported    = errors.New("unsupported")
	ErrUnknownImage   = errors.New("unknown_image")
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
	ErrFileInvalid = model.ErrFileInvalid
	// ErrFileNotRegular means files.read named a directory or another
	// non-regular file. It travels as file_not_regular so the client can
	// list the directory instead of reporting an error, as the local Files
	// panel does.
	ErrFileNotRegular = model.ErrFileNotRegular
	// ErrGitRepoInvalid means a repo-aware git.status or git.diff named a
	// repository that is not one of the project's: a relative or escaping
	// path, a subdirectory of a repository, or a directory Git does not
	// report as the worktree toplevel. It travels as bad_request. The shared
	// host package defines it, so a host-backed read and a legacy fixture
	// answer to the same check.
	ErrGitRepoInvalid = model.ErrGitRepoInvalid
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

// Snapshot is the desktop state a mobile client sees.
type Snapshot struct {
	Version  uint64           `json:"version"`
	Chats    []ChatSummary    `json:"chats"`
	Runs     []RunSummary     `json:"runs"`
	Projects []ProjectSummary `json:"projects"`
}

// ChatSummary is one row in the mobile chat list.
type ChatSummary struct {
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

type ChatReplyAttention struct {
	Kind    string `json:"kind"`
	ItemID  string `json:"item_id"`
	Summary string `json:"summary"`
}

type ChatPrompt struct {
	ItemID   string `json:"item_id"`
	Tool     string `json:"tool"`
	Question bool   `json:"question,omitempty"`
}

// ChatPresentation is one client's change to the fields a chat row shows. A nil
// field stays as it is. The caller sends intent, never a stamp: the host owns
// the archive time, and the policy that decides whether it may move, so every
// device refuses for the same reasons the desktop does.
type ChatPresentation struct {
	Title    *string `json:"title,omitempty"`
	Archived *bool   `json:"archived,omitempty"`
}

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

// ProjectBotSummary is one bot record as the phone lists it.
type ProjectBotSummary struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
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

// ChatImageRef is one fetchable picture of a chat row. Index is the position
// the request must echo: a person's attachment index, or the row's
// Markdown-image order for an assistant message.
type ChatImageRef struct {
	Index     int    `json:"index"`
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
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

// ChatImageResult is one picture fetched by chat.image. Data is raw image
// bytes; encoding/json renders it as base64.
type ChatImageResult struct {
	MediaType string `json:"media_type"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Data      []byte `json:"data"`
}

// ChatFileResult is one file, directory, image, or candidate list fetched by
// chat.file for a chat link reference.
type ChatFileResult struct {
	Path           string            `json:"path"`
	Dir            bool              `json:"dir,omitempty"`
	Entries        []model.FileEntry `json:"entries,omitempty"`
	Size           int64             `json:"size,omitempty"`
	Binary         bool              `json:"binary,omitempty"`
	Truncated      bool              `json:"truncated,omitempty"`
	Text           string            `json:"text,omitempty"`
	ImageMediaType string            `json:"image_media_type,omitempty"`
	ImageWidth     int               `json:"image_width,omitempty"`
	ImageHeight    int               `json:"image_height,omitempty"`
	ImageData      []byte            `json:"image_data,omitempty"`
	Candidates     []string          `json:"candidates,omitempty"`
	Notice         string            `json:"notice,omitempty"`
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

// ChatAttachmentUpload is one non-image file attached to chat.send. The
// client uploads the original bytes through blob.put first and sends only the
// content address plus display metadata.
type ChatAttachmentUpload struct {
	BlobID    string `json:"blob_id"`
	Name      string `json:"name"`
	MediaType string `json:"media_type,omitempty"`
	Size      int64  `json:"size,omitempty"`
}

// BlobCheckResult is blob.check's result: the requested ids this host does
// not hold, in request order.
type BlobCheckResult struct {
	Missing []string `json:"missing"`
}

// BlobPutResult acknowledges one blob.put chunk. Received echoes the chunk's
// seq so a client can resume after a reconnect.
type BlobPutResult struct {
	Received uint64 `json:"received"`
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

// BlobGetResult is one page of a blob. Data is raw bytes; encoding/json
// renders it as base64. Next is the offset after this page, and EOF says the
// blob ended at or before it.
type BlobGetResult struct {
	Data []byte `json:"data"`
	Next int64  `json:"next"`
	EOF  bool   `json:"eof"`
}

// blobWantedEvent tells a client which attachment ids the host needs before
// it can run a waiting item (spec 9). The event is additive: clients that do
// not know it ignore it, and a client that holds none of the ids does
// nothing.
type blobWantedEvent struct {
	IDs []string `json:"ids"`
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

// GitEntry is one porcelain v1 status row. The Git domain's types are the
// wire types: the desktop panel, the host process and the phone all speak the
// same shape, so a read has exactly one mapping.
type GitEntry = model.Entry

// GitText is one block of Git output.
type GitText = model.Diff

// GitCommitSummary is one row of the recent history.
type GitCommitSummary = model.GitCommitSummary

// GitStatusResult is one project's working-tree state. Error carries the
// first command failure's text; the other sections still fill.
type GitStatusResult = model.StatusResult

// GitFileDiffResult is one status entry's patch, split by where the change
// is, like git.FileDiff.
type GitFileDiffResult = model.FileDiffResult

// GitUntrackedEntry is one untracked path of a whole-tree patch.
type GitUntrackedEntry = model.UntrackedEntry

// GitReposResult is one project's repository discovery.
type GitReposResult = model.ReposResult

// GitCommitResult is one commit's patch, the wire shape of the Git domain's
// DiffResult.
type GitCommitResult = model.CommitResult

// GitWorktreesResult is every worktree of one repository, the main one first.
type GitWorktreesResult = model.WorktreesResult

// GitWorktree is one worktree row.
type GitWorktree = model.Worktree

// GitBranchesResult is every local branch of one repository.
type GitBranchesResult = model.BranchesResult

// GitBranch is one local branch row.
type GitBranch = model.Branch

// The GitHub and Files domains' types are the host types, exactly as the Git
// domain's are: the desktop panel, the host process and the phone all speak
// one shape, so a read has exactly one mapping.
type (
	GitHubRepo           = model.GitHubRepo
	GitHubCheck          = model.Check
	GitHubPullRequest    = model.GitHubPullRequest
	GitHubRun            = model.GitHubRun
	GitHubIssue          = model.GitHubIssue
	GitHubSnapshotResult = model.GitHubSnapshotResult
	FileEntry            = model.FileEntry
	FilesListResult      = model.FilesListResult
	DirEntry             = model.DirEntry
	DirListResult        = model.DirListResult
	FilesReadResult      = model.FilesReadResult
	FilesSaveResult      = model.FilesSaveResult
)

type FilesSearchResult = model.FilesSearchResult

// TerminalText is the latest cached terminal projection for a run. Address is
// the hc address used by the desktop app and is never sent in events; the
// terminal.watch result reports it instead.
type TerminalText struct {
	Text     string `json:"text"`
	Complete bool   `json:"complete"`
	AtMS     int64  `json:"at_ms"`
	Address  string `json:"-"`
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

// --- project bot -----------------------------------------------------------
//
// The bot surface is read-only and additive. A host that implements
// BotBackend answers bot.board, bot.goals and bot.memory; a host that does not
// (or an older build) answers unsupported, and an older client never asks.

// Board group keys, in display order. The App derives the same grouping, so one
// test pins the two vocabularies together.
const (
	botBoardGroupRunning = "running"
	botBoardGroupWaiting = "waiting"
	botBoardGroupDone    = "done"
	botBoardGroupAnomaly = "anomaly"
)

var botBoardGroupOrder = []string{
	botBoardGroupRunning,
	botBoardGroupWaiting,
	botBoardGroupDone,
	botBoardGroupAnomaly,
}

// BotBoardGroupKeys returns the wire order of the four board groups. Every
// bot.board response carries all four, in this order, whether or not they have
// rows, so a client can draw four stable headings.
func BotBoardGroupKeys() []string {
	return append([]string(nil), botBoardGroupOrder...)
}

// BotBoardGroupTitle is the heading of one board group.
func BotBoardGroupTitle(key string) string {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case botBoardGroupRunning:
		return "进行中"
	case botBoardGroupWaiting:
		return "等你"
	case botBoardGroupDone:
		return "完成"
	case botBoardGroupAnomaly:
		return "异常"
	}
	return key
}

// The bot surface's wire caps. They keep one response inside one encrypted
// frame however large the host's board, goals or memory grows, and a cut is
// always reported through Truncated (or, for one entry's body, an ellipsis).
const (
	// BotBoardRowsPerGroup caps how many rows one group carries.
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
	botRowTitleMax    = 200
	botRowStatusMax   = 80
	botGoalTitleMax   = 200
	botGoalStatusMax  = 32
	botGoalStepMax    = 300
	botProgressMax    = 2 << 10
	botTombstoneMax   = 300
	botPendingBodyMax = BotBodyMaxBytes
)

// BotBoardRow is one board line: the three things the design allows, plus the
// chat the row jumps to.
type BotBoardRow struct {
	// ChatID is the jump target: opening the row opens this chat.
	ChatID         string `json:"chat_id"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	LastActivityMS int64  `json:"last_activity_ms"`
}

// BotBoardGroup is one heading and its rows. Every response carries the four
// groups in BotBoardGroupKeys order.
type BotBoardGroup struct {
	Key   string        `json:"key"`
	Title string        `json:"title"`
	Rows  []BotBoardRow `json:"rows"`
}

// BotBoardResult is bot.board's reply: one project's deterministic board.
type BotBoardResult struct {
	ProjectID string          `json:"project_id"`
	Groups    []BotBoardGroup `json:"groups"`
}

// BotGoalStep is one plan step of a goal.
type BotGoalStep struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// BotGoalProgress is one conclusion recorded after a run.
type BotGoalProgress struct {
	AtMS       int64  `json:"at_ms"`
	Conclusion string `json:"conclusion"`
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

// BotGoalsResult is bot.goals' reply.
type BotGoalsResult struct {
	ProjectID string    `json:"project_id"`
	Goals     []BotGoal `json:"goals"`
	Truncated bool      `json:"truncated,omitempty"`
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

// BotMemoryResult is bot.memory's reply.
type BotMemoryResult struct {
	ProjectID  string               `json:"project_id"`
	Entries    []BotMemoryEntry     `json:"entries"`
	Goals      []BotGoal            `json:"goals"`
	Pending    []BotMemoryPending   `json:"pending"`
	Tombstones []BotMemoryTombstone `json:"tombstones"`
	Truncated  bool                 `json:"truncated,omitempty"`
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

type BotMemorySaved struct {
	ID string `json:"id"`
}

// BotRenameResult is bot.rename's reply: the bot chat that was renamed and the
// name both the bot record and the chat title now carry.
type BotRenameResult struct {
	ChatID string `json:"chat_id"`
	Name   string `json:"name"`
}

// BotCreateResult is bot.create's reply: the new bot id, its project, its
// dedicated bot chat id and its effective name.
type BotCreateResult struct {
	BotID     string `json:"bot_id"`
	ProjectID string `json:"project_id"`
	ChatID    string `json:"chat_id"`
	Name      string `json:"name"`
}

// BotOwnerResult is bot.owner's reply: the project and its owner after the
// write, both empty when the assignment was cleared.
type BotOwnerResult struct {
	ProjectID string `json:"project_id"`
	HomeID    string `json:"home_id,omitempty"`
	BotID     string `json:"bot_id,omitempty"`
}

// BotDeleteResult is bot.delete's reply: the removed standalone bot home,
// the chats archived by the delete, and any projects unassigned from it.
type BotDeleteResult struct {
	HomeID          string   `json:"home_id"`
	BotID           string   `json:"bot_id"`
	ArchivedChatIDs []string `json:"archived_chat_ids,omitempty"`
	UnassignedIDs   []string `json:"unassigned_project_ids,omitempty"`
}

// botClip cuts text to at most max bytes on a rune boundary and marks the cut,
// so a clipped body never splits a rune and never pretends to be whole.
func botClip(text string, max int) string {
	if max <= 0 || len(text) <= max {
		return text
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

// botClipStrings trims each value, drops empty ones and caps the count.
func botClipStrings(values []string, max, maxBytes int) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = botClip(strings.TrimSpace(value), maxBytes)
		if value == "" {
			continue
		}
		if len(out) == max {
			break
		}
		out = append(out, value)
	}
	return out
}

// normalizeBotBoard makes the wire shape deterministic: the four groups in the
// design's order with their canonical titles, rows capped, empty chat ids
// dropped. A backend cannot change the group vocabulary, so a client never has
// to guess a heading.
func normalizeBotBoard(result BotBoardResult) BotBoardResult {
	byKey := make(map[string]BotBoardGroup, len(result.Groups))
	for _, group := range result.Groups {
		key := strings.ToLower(strings.TrimSpace(group.Key))
		if key == "" {
			continue
		}
		if _, seen := byKey[key]; seen {
			continue
		}
		byKey[key] = group
	}
	out := BotBoardResult{
		ProjectID: strings.TrimSpace(result.ProjectID),
		Groups:    make([]BotBoardGroup, 0, len(botBoardGroupOrder)),
	}
	for _, key := range botBoardGroupOrder {
		group := byKey[key]
		rows := make([]BotBoardRow, 0, len(group.Rows))
		for _, row := range group.Rows {
			chatID := strings.TrimSpace(row.ChatID)
			if chatID == "" {
				continue
			}
			if len(rows) == BotBoardRowsPerGroup {
				break
			}
			rows = append(rows, BotBoardRow{
				ChatID:         chatID,
				Title:          botClip(strings.TrimSpace(row.Title), botRowTitleMax),
				Status:         botClip(strings.TrimSpace(row.Status), botRowStatusMax),
				LastActivityMS: row.LastActivityMS,
			})
		}
		out.Groups = append(out.Groups, BotBoardGroup{
			Key:   key,
			Title: BotBoardGroupTitle(key),
			Rows:  rows,
		})
	}
	return out
}

// clampBotGoal copies one goal inside the wire caps. It reports whether
// anything was cut so the caller can set Truncated.
func clampBotGoal(goal BotGoal) (BotGoal, bool) {
	cut := false
	out := BotGoal{
		ID:        strings.TrimSpace(goal.ID),
		Title:     botClip(strings.TrimSpace(goal.Title), botGoalTitleMax),
		Status:    botClip(strings.TrimSpace(goal.Status), botGoalStatusMax),
		UpdatedMS: goal.UpdatedMS,
	}
	plan := goal.Plan
	if len(plan) > BotGoalPlanMax {
		plan = plan[:BotGoalPlanMax]
		cut = true
	}
	out.Plan = make([]BotGoalStep, 0, len(plan))
	for _, step := range plan {
		text := botClip(strings.TrimSpace(step.Text), botGoalStepMax)
		if text == "" {
			continue
		}
		out.Plan = append(out.Plan, BotGoalStep{Text: text, Done: step.Done})
	}
	progress := goal.Progress
	if len(progress) > BotGoalProgressMax {
		progress = progress[:BotGoalProgressMax]
		cut = true
	}
	out.Progress = make([]BotGoalProgress, 0, len(progress))
	for _, entry := range progress {
		conclusion := botClip(strings.TrimSpace(entry.Conclusion), botProgressMax)
		if conclusion == "" {
			continue
		}
		out.Progress = append(out.Progress, BotGoalProgress{AtMS: entry.AtMS, Conclusion: conclusion})
	}
	if len(goal.Chats) > BotGoalLinksMax || len(goal.Runs) > BotGoalLinksMax {
		cut = true
	}
	out.Chats = botClipStrings(goal.Chats, BotGoalLinksMax, 128)
	out.Runs = botClipStrings(goal.Runs, BotGoalLinksMax, 128)
	return out, cut
}

// clampBotGoals applies the caps to a goals reply and then trims trailing
// goals until the encoded response fits the wire budget.
func clampBotGoals(result BotGoalsResult) BotGoalsResult {
	out := BotGoalsResult{
		ProjectID: strings.TrimSpace(result.ProjectID),
		Goals:     make([]BotGoal, 0, len(result.Goals)),
		Truncated: result.Truncated,
	}
	for _, goal := range result.Goals {
		clamped, cut := clampBotGoal(goal)
		if clamped.ID == "" {
			continue
		}
		out.Truncated = out.Truncated || cut
		out.Goals = append(out.Goals, clamped)
	}
	if len(out.Goals) > BotGoalsMax {
		out.Goals = out.Goals[:BotGoalsMax]
		out.Truncated = true
	}
	for len(out.Goals) > 0 && botResultTooLarge(out) {
		out.Goals = out.Goals[:len(out.Goals)-1]
		out.Truncated = true
	}
	return out
}

// clampBotMemory applies the caps to a memory reply. Entries keep their whole
// body up to BotBodyMaxBytes, then the trailing items of each list are dropped
// until the response fits the wire budget.
func clampBotMemory(result BotMemoryResult) BotMemoryResult {
	out := BotMemoryResult{
		ProjectID:  strings.TrimSpace(result.ProjectID),
		Entries:    make([]BotMemoryEntry, 0, len(result.Entries)),
		Goals:      make([]BotGoal, 0, len(result.Goals)),
		Pending:    make([]BotMemoryPending, 0, len(result.Pending)),
		Tombstones: make([]BotMemoryTombstone, 0, len(result.Tombstones)),
		Truncated:  result.Truncated,
	}
	for _, entry := range result.Entries {
		if len(out.Entries) == BotMemoryEntriesMax {
			out.Truncated = true
			break
		}
		entry.ID = strings.TrimSpace(entry.ID)
		if entry.ID == "" {
			continue
		}
		entry.Scope = botClip(strings.TrimSpace(entry.Scope), 16)
		entry.Kind = botClip(strings.TrimSpace(entry.Kind), 32)
		body := botClip(strings.TrimSpace(entry.Body), BotBodyMaxBytes)
		if body != strings.TrimSpace(entry.Body) {
			entry.Truncated = true
			out.Truncated = true
		}
		entry.Body = body
		entry.Tags = botClipStrings(entry.Tags, 32, 80)
		out.Entries = append(out.Entries, entry)
	}
	for _, goal := range result.Goals {
		if len(out.Goals) == BotGoalsMax {
			out.Truncated = true
			break
		}
		clamped, cut := clampBotGoal(goal)
		if clamped.ID == "" {
			continue
		}
		out.Truncated = out.Truncated || cut
		out.Goals = append(out.Goals, clamped)
	}
	for _, pending := range result.Pending {
		if len(out.Pending) == BotMemoryPendingMax {
			out.Truncated = true
			break
		}
		pending.ID = strings.TrimSpace(pending.ID)
		if pending.ID == "" {
			continue
		}
		pending.Scope = botClip(strings.TrimSpace(pending.Scope), 16)
		pending.Kind = botClip(strings.TrimSpace(pending.Kind), 32)
		pending.Body = botClip(strings.TrimSpace(pending.Body), botPendingBodyMax)
		out.Pending = append(out.Pending, pending)
	}
	for _, tombstone := range result.Tombstones {
		if len(out.Tombstones) == BotMemoryTombstonesMax {
			out.Truncated = true
			break
		}
		tombstone.ID = strings.TrimSpace(tombstone.ID)
		if tombstone.ID == "" {
			continue
		}
		tombstone.Body = botClip(strings.TrimSpace(tombstone.Body), botTombstoneMax)
		out.Tombstones = append(out.Tombstones, tombstone)
	}
	count := len(out.Entries) + len(out.Pending) + len(out.Tombstones) + len(out.Goals)
	if count == 0 || !botResultTooLarge(out) {
		return out
	}

	keep := func(n int) BotMemoryResult {
		result := out
		result.Truncated = true
		result.Goals = out.Goals[:min(n, len(out.Goals))]
		n -= len(result.Goals)
		result.Tombstones = out.Tombstones[:min(n, len(out.Tombstones))]
		n -= len(result.Tombstones)
		result.Pending = out.Pending[:min(n, len(out.Pending))]
		n -= len(result.Pending)
		result.Entries = out.Entries[:n]
		return result
	}
	dropped := sort.Search(count, func(i int) bool {
		return !botResultTooLarge(keep(count - i - 1))
	})
	return keep(max(0, count-dropped-1))
}

// botResultTooLarge reports whether one bot reply would encode past the wire
// budget. The boolean result pins the shape json.Marshal produces for the
// response body, with headroom for the envelope.
func botResultTooLarge(result any) bool {
	raw, err := json.Marshal(result)
	if err != nil {
		return true
	}
	return len(raw) > BotResultBudgetBytes
}

// Wire message envelopes.

type request struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Trace  string          `json:"trace,omitempty"`
}

type response struct {
	ID     int64          `json:"id"`
	OK     bool           `json:"ok"`
	Result any            `json:"result,omitempty"`
	Error  *protocolError `json:"error,omitempty"`
}

type protocolError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type event struct {
	Event string `json:"event"`
	Data  any    `json:"data"`
}

type chatsEvent struct {
	Version uint64        `json:"version"`
	Chats   []ChatSummary `json:"chats"`
}

type runsEvent struct {
	Version uint64       `json:"version"`
	Runs    []RunSummary `json:"runs"`
}

type projectsEvent struct {
	Version  uint64           `json:"version"`
	Projects []ProjectSummary `json:"projects"`
}

type chatEvent struct {
	ChatID           string     `json:"chat_id"`
	Version          uint64     `json:"version"`
	Items            []ChatItem `json:"items"`
	Truncated        bool       `json:"truncated"`
	ObservedRepo     string     `json:"observed_repo,omitempty"`
	ObservedWorktree string     `json:"observed_worktree,omitempty"`
	ObservedRev      uint64     `json:"observed_rev,omitempty"`
}

// chatSettingsEvent is pushed whenever the open chat's settings differ from
// what that connection last received.
type chatSettingsEvent struct {
	ChatID   string       `json:"chat_id"`
	Settings ChatSettings `json:"settings"`
}

// chatCommandsEvent is pushed whenever the open chat's slash-command state
// differs from what that connection last received. The embedded result keeps
// the event flat on the wire: chat_id beside commands, loaded, error and
// revision.
type chatCommandsEvent struct {
	ChatID string `json:"chat_id"`
	ChatCommandsResult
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

func nonNilChatBtw(v ChatBtwState) ChatBtwState {
	if v.Turns == nil {
		v.Turns = []ChatBtwTurn{}
	}
	return v
}

// The three things a chat can be doing without the person: work that is
// running now, time that will bring it back, and a plan it is walking.
const (
	ChatActivityLoop = "loop" // a scheduled or recurring prompt
	ChatActivityTodo = "todo" // one item of the engine's plan
	ChatActivityTask = "task" // background command, monitor stream, subagent, hc worker
)

// One lifecycle for every kind, so the chip, the controls and the tests have
// a single set of states to reason about.
const (
	ChatActivityPending   = "pending" // a todo not started, a loop waiting
	ChatActivityRunning   = "running"
	ChatActivityDone      = "done"
	ChatActivityFailed    = "failed"
	ChatActivityCancelled = "cancelled"
)

// Where an activity comes from: the chat engine's own tools, or a terminal
// this host runs for the chat.
const (
	ChatActivitySourceEngine = "engine"
	ChatActivitySourceHost   = "host"
)

// ChatStop says how to end an activity: natively, by instructing the engine
// to call Tool with ID, or by killing the hc terminal named by ID.
type ChatStop struct {
	Tool string `json:"tool"` // TaskStop / CronDelete / manage_task / hc
	ID   string `json:"id"`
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

func nonNilChatAgentStatus(v ChatAgentStatus) ChatAgentStatus {
	if v.Activities == nil {
		v.Activities = []ChatActivity{}
	}
	return v
}

// ChatActivityEmpty reports whether a snapshot has nothing to show.
func ChatActivityEmpty(v ChatAgentStatus) bool { return len(v.Activities) == 0 }

// chatDeltaEvent is the incremental form of chatEvent. Upsert replaces items
// with matching IDs and appends the rest in order; Remove drops IDs. Reset
// says the client must replace the whole thread with Upsert. BaseVersion is
// the version the client is expected to hold.
type chatDeltaEvent struct {
	ChatID           string     `json:"chat_id"`
	BaseVersion      uint64     `json:"base_version"`
	Version          uint64     `json:"version"`
	Upsert           []ChatItem `json:"upsert"`
	Remove           []string   `json:"remove,omitempty"`
	Reset            bool       `json:"reset,omitempty"`
	ObservedRepo     string     `json:"observed_repo,omitempty"`
	ObservedWorktree string     `json:"observed_worktree,omitempty"`
	ObservedRev      uint64     `json:"observed_rev,omitempty"`
}

type terminalEvent struct {
	RunID string `json:"run_id"`
	TerminalText
}

type helloEvent struct {
	ServerVersion string   `json:"server_version"`
	DeviceName    string   `json:"device_name"`
	Hosts         []string `json:"hosts,omitempty"`
	// HostAPI is the host interface version this build implements. The
	// client requires a minimum and tells the person once to upgrade when the
	// host is older, instead of probing every feature. A host that predates
	// the field omits it, which reads as version zero.
	HostAPI int `json:"host_api,omitempty"`
	// Domains names the panels this host serves. It is omitted when every
	// domain this version defines is available; a same-version host with a
	// missing domain clears that bit and the panel shows one disabled state.
	Domains     uint32 `json:"domains,omitempty"`
	ChatRestart *bool  `json:"chat_restart,omitempty"`
	// ChatBlobImages says chat.send accepts image blob references uploaded
	// through blob.put. Older hosts omit it, so clients keep sending inline.
	ChatBlobImages *bool `json:"chat_blob_images,omitempty"`
	// ChatAttachments says chat.send accepts generic file references in its
	// attachments array. Older hosts omit it, so clients hide file picking.
	ChatAttachments *bool                 `json:"chat_attachments,omitempty"`
	ScreenCast      *screenCastCapability `json:"screen_cast,omitempty"`
	// SyncEpoch identifies this server process. A client echoes the epoch
	// with its cached chat versions to resume with a delta; a different
	// epoch means a restart and a full snapshot.
	SyncEpoch string `json:"sync_epoch,omitempty"`
	// Relay and Room let an already-paired phone follow a relay address
	// change without scanning a new code. Older phones ignore them.
	Relay string `json:"relay,omitempty"`
	Room  string `json:"room,omitempty"`
}

type noticeEvent struct {
	Text    string `json:"text"`
	IsError bool   `json:"is_error"`
}

// Handshake lines (plaintext JSON inside TLS, before frames are encrypted).

type helloMessage struct {
	T string `json:"t"`
	V int    `json:"v"`
	// HV is the application handshake version. HandshakeVersion (2) is the
	// only one this build accepts; a peer that omits it is an older one and
	// is refused rather than served with the static-PSK-only v1 handshake.
	HV         int              `json:"hv,omitempty"`
	DeviceID   string           `json:"device_id"`
	DeviceName string           `json:"device_name"`
	CNonce     string           `json:"c_nonce"`
	Eph        string           `json:"eph"`
	Proof      string           `json:"proof"`
	Tunnel     *tunnelHello     `json:"tunnel,omitempty"`
	ScreenCast *screenCastHello `json:"screen_cast,omitempty"`
	// Local marks a same-user Unix socket hello. Only the local acceptor
	// serves it; a paired transport (QUIC, relay) rejects it even though it
	// arrives on an otherwise valid stream.
	Local bool `json:"local,omitempty"`
}

type tunnelHello struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

type tunnelAck struct {
	T     string `json:"t"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// PreviewOpenParams names a loopback web server on the host to expose on its
// Tailscale (or LAN) address.
type PreviewOpenParams struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

// PreviewOpenResult returns the host-side reverse proxy origin for preview.open.
type PreviewOpenResult struct {
	URL       string `json:"url"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Tailscale bool   `json:"tailscale,omitempty"`
}

func normalizeTunnelTarget(host string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "localhost":
		return "localhost", true
	case "127.0.0.1":
		return "127.0.0.1", true
	case "0.0.0.0":
		return "127.0.0.1", true
	case "::1", "[::1]":
		return "::1", true
	}
	return "", false
}

func validTunnelPort(port int) bool { return port >= 1024 && port <= 65535 }

type welcomeMessage struct {
	T string `json:"t"`
	V int    `json:"v"`
	// HV is the application handshake version. A client refuses a welcome
	// that does not carry the version it asked for, so an older host cannot
	// silently fall back to the static-PSK-only exchange.
	HV     int    `json:"hv,omitempty"`
	SNonce string `json:"s_nonce"`
	Eph    string `json:"eph"`
	Proof  string `json:"proof"`
	// Error is set only when the host refuses the hello's handshake version;
	// the field is additive so older clients simply reject the missing nonce.
	Error string `json:"error,omitempty"`
	// Streams says this host carries several logical connections on one QUIC
	// connection, one per stream. It is a host capability, not a protocol
	// version: a host that omits it is an older one, and the client then opens
	// one connection per logical connection exactly as before. Older clients
	// ignore the field.
	Streams bool `json:"streams,omitempty"`
}

func errorCode(err error) string {
	if err == nil {
		return ""
	}
	if coded, ok := err.(interface{ ErrorCode() string }); ok {
		if code := coded.ErrorCode(); code != "" {
			return code
		}
	}
	switch {
	case errors.Is(err, ErrUnknownChat):
		return "unknown_chat"
	case errors.Is(err, ErrUnknownProject):
		return "unknown_project"
	case errors.Is(err, ErrBusy):
		return "busy"
	case errors.Is(err, ErrNotReady):
		return "not_ready"
	case errors.Is(err, ErrStale):
		return "stale"
	case errors.Is(err, ErrUnknownRun):
		return "unknown_run"
	case errors.Is(err, ErrUnsupported):
		return "unsupported"
	case errors.Is(err, ErrUnknownImage):
		return "unknown_image"
	case errors.Is(err, ErrUnknownBlob):
		return "unknown_blob"
	case errors.Is(err, ErrStorageFull):
		return "storage_full"
	case errors.Is(err, ErrBlobInvalid):
		return "bad_request"
	case errors.Is(err, ErrSyncBacklog):
		return "sync_backlog"
	case errors.Is(err, localsync.ErrClockSkew):
		return "clock_skew"
	case errors.Is(err, localsync.ErrForgedOp):
		return "forged_op"
	case errors.Is(err, localsync.ErrEpochMismatch):
		return "sync_epoch_mismatch"
	case errors.Is(err, localsync.ErrPeerDevice):
		return "device_mismatch"
	case errors.Is(err, ErrFileInvalid):
		return "bad_request"
	case errors.Is(err, ErrFileNotRegular):
		return ErrorCodeFileNotRegular
	case errors.Is(err, ErrGitRepoInvalid), errors.Is(err, model.ErrGitRepoInvalid),
		errors.Is(err, model.ErrGitPathInvalid):
		return "bad_request"
	case errors.Is(err, ErrBotInvalid), errors.Is(err, ErrChatTitleInvalid):
		return "bad_request"
	case errors.Is(err, ErrChatRefused):
		return "chat_refused"
	case errors.Is(err, model.ErrGitWatchUnavailable):
		return "unsupported"
	case errors.Is(err, model.ErrUnknownChat):
		return "unknown_chat"
	case errors.Is(err, model.ErrUnknownProject):
		return "unknown_project"
	case errors.Is(err, model.ErrChatTerminalLimit):
		return "bad_request"
	case errors.Is(err, model.ErrTerminalUnavailable):
		return "not_ready"
	case errors.Is(err, model.ErrNotReady):
		return "not_ready"
	case errors.Is(err, model.ErrOutdated):
		return "unsupported"
	default:
		// A phone synced with a link for another workspace. The typed error is
		// defined by the sync engine; the wire code is part of the M5 pairing
		// contract so the client can say "re-pair" instead of "sync failed".
		var workspaceMismatch *localsync.WorkspaceError
		if errors.As(err, &workspaceMismatch) {
			return "workspace_mismatch"
		}
		return "internal"
	}
}

func nonNilChats(v []ChatSummary) []ChatSummary {
	if v == nil {
		return []ChatSummary{}
	}
	return v
}

// nonNilChatCommands renders an empty command list as [] instead of null, so a
// client can rely on the field's shape in every state.
func nonNilChatCommands(v ChatCommandsResult) ChatCommandsResult {
	if v.Commands == nil {
		v.Commands = []ChatCommand{}
	}
	return v
}

func nonNilRuns(v []RunSummary) []RunSummary {
	if v == nil {
		return []RunSummary{}
	}
	return v
}

func nonNilProjects(v []ProjectSummary) []ProjectSummary {
	if v == nil {
		return []ProjectSummary{}
	}
	return v
}

func nonNilItems(v []ChatItem) []ChatItem {
	if v == nil {
		return []ChatItem{}
	}
	return v
}

func nonNilStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}
