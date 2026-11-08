package remote

import (
	"encoding/json"
	"errors"
)

// Protocol constants shared with the iOS client.
const (
	// ALPN is the QUIC application protocol name.
	ALPN = "jijm/1"
	// ServerVersion is reported in the hello event.
	ServerVersion = "dev"

	// MaxChatImageBytes caps the raw bytes of one chat.image response. A
	// frame's base64 form expands by 4/3, so 600 KiB becomes 800 KiB, which
	// still fits MaxFrameSize after the response envelope and AEAD tag.
	MaxChatImageBytes = 600 << 10

	// MaxChatImages caps how many pictures one chat.send may attach. The
	// phone's share sheet sends a handful at a time, and the desktop keeps
	// only in-memory attachments anyway.
	MaxChatImages = 4

	// MaxChatUploadBytes caps the decoded bytes of every picture in one
	// chat.send request. Base64 expands by 4/3, so 600 KiB becomes 800 KiB,
	// which still fits MaxFrameSize after the request envelope and AEAD tag.
	MaxChatUploadBytes = MaxChatImageBytes

	// MaxShellInputBytes caps one shell.input's text. A command longer than
	// this is not something a person types on a phone keyboard, and the cap
	// keeps a hostile client from spraying a shell through one request.
	MaxShellInputBytes = 4 << 10

	// MaxShellTextBytes caps one shell event's text. The tail is kept: the
	// prompt and the newest output are what the phone mirrors.
	MaxShellTextBytes = 64 << 10
)

// Backend errors are translated to protocol error codes.
var (
	ErrUnknownChat    = errors.New("unknown_chat")
	ErrUnknownProject = errors.New("unknown_project")
	ErrBusy           = errors.New("busy")
	ErrNotReady       = errors.New("not_ready")
	ErrStale          = errors.New("stale")
	ErrUnknownRun     = errors.New("unknown_run")
	ErrUnsupported    = errors.New("unsupported")
	ErrUnknownImage   = errors.New("unknown_image")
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
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	ProjectID     string   `json:"project_id"`
	ProjectName   string   `json:"project_name"`
	UpdatedMS     int64    `json:"updated_ms"`
	Preview       string   `json:"preview"`
	Status        string   `json:"status"`
	NeedsApproval bool     `json:"needs_approval"`
	RunIDs        []string `json:"run_ids"`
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
}

// ChatSnapshot is the projection of one open chat. At most the last 200 items
// are included; Truncated says that older items were left out.
type ChatSnapshot struct {
	Version   uint64     `json:"version"`
	Items     []ChatItem `json:"items"`
	Truncated bool       `json:"truncated"`
}

// ChatItem is one transcript row.
type ChatItem struct {
	ID              string `json:"id"`
	Kind            string `json:"kind"`
	Text            string `json:"text"`
	RunID           string `json:"run_id"`
	ToolName        string `json:"tool_name"`
	ToolDetail      string `json:"tool_detail"`
	ToolSummary     string `json:"tool_summary"`
	ToolDone        bool   `json:"tool_done"`
	ToolOK          bool   `json:"tool_ok"`
	ToolUnknown     bool   `json:"tool_unknown"`
	PermissionID    int    `json:"permission_id"`
	PermissionState string `json:"permission_state"`
	PermissionNote  string `json:"permission_note"`
	PermissionError string `json:"permission_error"`
	HasImages       bool   `json:"has_images"`
	// Images names the pictures this row can serve through chat.image. The
	// bytes never travel in a snapshot or delta.
	Images []ChatImageRef `json:"images,omitempty"`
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

// ChatImageUpload is one picture a phone attaches to chat.send. Data is the
// file as read; encoding/json renders it as base64.
type ChatImageUpload struct {
	Name      string `json:"name,omitempty"`
	MediaType string `json:"media_type"`
	Data      []byte `json:"data"`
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

// ChatSettings is the projection of a chat's model, reasoning effort and
// permission mode. It is cheap to build so Publish can compare one every
// tick. Models always starts with the default choice whose value is empty.
type ChatSettings struct {
	Model         string               `json:"model"`
	ModelName     string               `json:"model_name"`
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

// GitEntry is one porcelain v1 status row. Orig is the previous path of a
// rename or copy and is omitted otherwise.
type GitEntry struct {
	X    string `json:"x"`
	Y    string `json:"y"`
	Path string `json:"path"`
	Orig string `json:"orig,omitempty"`
}

// GitText is one block of Git output. Truncated says the text was cut before
// it could exceed one protocol frame; Note explains an empty text that still
// has something to say, as an untracked directory.
type GitText struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
	Note      string `json:"note,omitempty"`
}

// GitCommitSummary is one row of the recent history.
type GitCommitSummary struct {
	Hash    string `json:"hash"`
	Short   string `json:"short"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	TimeMS  int64  `json:"time_ms"`
}

// GitStatusResult is one project's working-tree state. Error carries the
// first command failure's text; the other sections still fill.
type GitStatusResult struct {
	ProjectID    string             `json:"project_id"`
	Branch       string             `json:"branch"`
	Upstream     string             `json:"upstream,omitempty"`
	UpstreamGone bool               `json:"upstream_gone,omitempty"`
	Detached     bool               `json:"detached,omitempty"`
	NoCommits    bool               `json:"no_commits,omitempty"`
	Ahead        int                `json:"ahead"`
	Behind       int                `json:"behind"`
	Changed      int                `json:"changed"`
	Untracked    int                `json:"untracked"`
	Truncated    bool               `json:"truncated,omitempty"`
	Entries      []GitEntry         `json:"entries"`
	Stat         GitText            `json:"stat"`
	Log          []GitCommitSummary `json:"log"`
	Error        string             `json:"error,omitempty"`
}

// GitFileDiffResult is one status entry's patch, split by where the change
// is, like git.FileDiff.
type GitFileDiffResult struct {
	Path      string  `json:"path"`
	Untracked bool    `json:"untracked,omitempty"`
	Staged    GitText `json:"staged"`
	Work      GitText `json:"work"`
	Error     string  `json:"error,omitempty"`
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

// Wire message envelopes.

type request struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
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
	ChatID    string     `json:"chat_id"`
	Version   uint64     `json:"version"`
	Items     []ChatItem `json:"items"`
	Truncated bool       `json:"truncated"`
}

// chatSettingsEvent is pushed whenever the open chat's settings differ from
// what that connection last received.
type chatSettingsEvent struct {
	ChatID   string       `json:"chat_id"`
	Settings ChatSettings `json:"settings"`
}

// chatDeltaEvent is the incremental form of chatEvent. Upsert replaces items
// with matching IDs and appends the rest in order; Remove drops IDs. Reset
// says the client must replace the whole thread with Upsert. BaseVersion is
// the version the client is expected to hold.
type chatDeltaEvent struct {
	ChatID      string     `json:"chat_id"`
	BaseVersion uint64     `json:"base_version"`
	Version     uint64     `json:"version"`
	Upsert      []ChatItem `json:"upsert"`
	Remove      []string   `json:"remove,omitempty"`
	Reset       bool       `json:"reset,omitempty"`
}

type terminalEvent struct {
	RunID string `json:"run_id"`
	TerminalText
}

type helloEvent struct {
	ServerVersion string   `json:"server_version"`
	DeviceName    string   `json:"device_name"`
	Hosts         []string `json:"hosts,omitempty"`
	// SyncEpoch identifies this server process. A client echoes the epoch
	// with its cached chat versions to resume with a delta; a different
	// epoch means a restart and a full snapshot.
	SyncEpoch string `json:"sync_epoch,omitempty"`
}

type noticeEvent struct {
	Text    string `json:"text"`
	IsError bool   `json:"is_error"`
}

// Handshake lines (plaintext JSON inside TLS, before frames are encrypted).

type helloMessage struct {
	T          string `json:"t"`
	V          int    `json:"v"`
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	CNonce     string `json:"c_nonce"`
	Proof      string `json:"proof"`
}

type welcomeMessage struct {
	T      string `json:"t"`
	V      int    `json:"v"`
	SNonce string `json:"s_nonce"`
	Proof  string `json:"proof"`
}

func errorCode(err error) string {
	switch {
	case err == nil:
		return ""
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
	default:
		return "internal"
	}
}

func nonNilChats(v []ChatSummary) []ChatSummary {
	if v == nil {
		return []ChatSummary{}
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
