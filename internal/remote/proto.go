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
