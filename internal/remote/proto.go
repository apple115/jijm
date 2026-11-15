package remote

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"jijm/internal/localsync"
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

	// MaxShellFrameBytes caps one shell.frame event's VT data. A frame that
	// starts a client over carries the host's whole scrollback, so it is
	// split into as many consecutive events as it takes: base64 expands by
	// 4/3 and the sealed frame must stay under MaxFrameSize with room for
	// the event envelope. The client's terminal reads the events as one
	// byte stream, so a split changes nothing it shows.
	MaxShellFrameBytes = 192 << 10

	// MaxShellRawBytes caps one shell.raw request's bytes. It is the same
	// budget as one shell.input: a client splits what it types or pastes at
	// this bound, and a hostile client cannot spray a shell faster than
	// shell.input lets it.
	MaxShellRawBytes = MaxShellInputBytes

	// MaxShellCols and MaxShellRows bound a size a client may ask the host's
	// shell screen to take, so a hostile client cannot make the host lay out
	// an absurd grid.
	MaxShellCols = 1000
	MaxShellRows = 500

	// MaxComputerFrameBytes caps one computer.frame payload. The binary
	// envelope, the AEAD tag and the wire length prefix still fit
	// MaxFrameSize with room to spare, so an encoded picture never hits the
	// codec's silent drop path.
	MaxComputerFrameBytes = 700 << 10
	// MaxComputerTypeBytes caps one computer.type's text. A person's phone
	// keyboard does not produce more than a few sentences at a time, and the
	// native implementation spends about 12 ms per character.
	MaxComputerTypeBytes = 512
	// MaxComputerKeys caps one computer.keys' combinations.
	MaxComputerKeys = 8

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
	// without an error.
	MaxFilesListEntries = 2000

	// MaxFilesReadBytes caps one files.read's text. A longer file is cut to
	// this many bytes and marked Truncated.
	MaxFilesReadBytes = 1 << 20

	// FilesBinarySampleBytes is how much of a file decides whether it is
	// binary: a NUL byte or invalid UTF-8 in this prefix means files.read
	// returns no text.
	FilesBinarySampleBytes = 8 << 10
)

// ErrorCodeFileNotRegular is the wire code for ErrFileNotRegular. The
// client turns it into a directory listing instead of an error, as the
// desktop's local Files panel does.
const ErrorCodeFileNotRegular = "file_not_regular"

// ValidDirListPath reports whether raw is an acceptable dir.list argument:
// empty (the host user's home) or an absolute path with no NUL bytes. The
// host resolves empty to its own home.
func ValidDirListPath(raw string) bool {
	if strings.IndexByte(raw, 0) >= 0 {
		return false
	}
	return raw == "" || filepath.IsAbs(raw)
}

// ValidBlobID accepts one blob id: a SHA-256 in lowercase hex. Nothing else
// ever names stored bytes, and anything else could escape the store
// directory.
func ValidBlobID(id string) bool {
	if len(id) != 64 {
		return false
	}
	for _, r := range id {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// Computer frame media types. H.264 is the primary stream; JPEG is the
// fallback when VideoToolbox is unavailable or a frame cannot be encoded.
const (
	ComputerMediaH264 = "video/h264"
	ComputerMediaJPEG = "image/jpeg"
)

// computerProfiles are the quality profiles computer.watch accepts. An empty
// profile means auto.
var computerProfiles = []string{"", "auto", "sharp", "saver"}

func validComputerProfile(profile string) bool {
	for _, value := range computerProfiles {
		if profile == value {
			return true
		}
	}
	return false
}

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
	ErrNoWindow       = errors.New("no_window")
	ErrPermission     = errors.New("permission")
	// ErrUnknownWindow means a computer.watch named a window that is not in
	// the latest list. It travels as bad_request.
	ErrUnknownWindow = errors.New("unknown_window")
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
	// leaves the project root. It travels as bad_request.
	ErrFileInvalid = errors.New("invalid_file_request")
	// ErrFileNotRegular means files.read named a directory or another
	// non-regular file. It travels as file_not_regular so the client can
	// list the directory instead of reporting an error, as the local Files
	// panel does.
	ErrFileNotRegular = errors.New("file_not_regular")
	// ErrGitRepoInvalid means a repo-aware git.status or git.diff named a
	// repository that is not one of the project's: a relative or escaping
	// path, a subdirectory of a repository, or a directory Git does not
	// report as the worktree toplevel. It travels as bad_request.
	ErrGitRepoInvalid = errors.New("invalid_git_repo")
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
	// NeedsAnswer marks a pending permission row that asks structured
	// questions, so the phone can say “需要你回答” instead of “待审批”.
	// It is additive: older clients ignore it and older servers omit it.
	NeedsAnswer bool     `json:"needs_answer,omitempty"`
	RunIDs      []string `json:"run_ids"`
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
	// Questions turns a permission row into an AskUserQuestion card. Such a
	// row is answered through chat.answer_question, never approval.resolve.
	Questions []ChatQuestion `json:"questions,omitempty"`
	// QuestionAnswers carries what the person chose once the card settled,
	// keyed by the question text.
	QuestionAnswers map[string]string `json:"question_answers,omitempty"`
	HasImages       bool              `json:"has_images"`
	// Images names the pictures this row can serve through chat.image. The
	// bytes never travel in a snapshot or delta.
	Images []ChatImageRef `json:"images,omitempty"`
	// ExecState is the host-owned item.exec state for a person's row. The
	// phone shows it as 排队中/等待附件/运行中/完成/失败/已中断.
	ExecState   string `json:"exec_state,omitempty"`
	ExecAttempt int    `json:"exec_attempt,omitempty"`
	ExecError   string `json:"exec_error,omitempty"`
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
	Messages []localsync.Message `json:"messages"`
	More     bool                `json:"more"`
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

// GitReposResult is one project's repository discovery. Root is the
// project's resolved path on the host. Paths are the absolute repository
// roots found under it, sorted; a project that is itself a repository
// reports that root. Limited says discovery stopped at its scan bounds.
// Error carries a discovery failure's text; the paths found so far remain.
type GitReposResult struct {
	ProjectID string   `json:"project_id"`
	Root      string   `json:"root"`
	Paths     []string `json:"paths"`
	Limited   bool     `json:"limited,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// GitCommitResult is one commit's patch. The patch is the same unified text
// the local panel shows, with git's own cap and note rules. Error carries the
// failed read's text, as git.diff does for a file.
type GitCommitResult struct {
	ProjectID string  `json:"project_id"`
	Hash      string  `json:"hash"`
	Patch     GitText `json:"patch"`
	Error     string  `json:"error,omitempty"`
}

// GitHubRepo is one checkout as the host inspected it. Remote is owner/name
// only when origin is a GitHub repository; HasRemote says an origin exists at
// all. The host fills these fields itself, so a client never joins a local
// path or remote.
type GitHubRepo struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Remote    string `json:"remote,omitempty"`
	HasRemote bool   `json:"has_remote,omitempty"`
	Branch    string `json:"branch,omitempty"`
}

// GitHubCheck is one CI check or status context.
type GitHubCheck struct {
	Name     string `json:"name"`
	State    string `json:"state"`
	Bucket   string `json:"bucket"`
	Event    string `json:"event,omitempty"`
	Workflow string `json:"workflow,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Link     string `json:"link,omitempty"`
}

// GitHubPullRequest is one branch's pull request with the checks rollup gh
// returned in the same read. UpdatedAtMS is Unix milliseconds.
type GitHubPullRequest struct {
	Number      int           `json:"number"`
	Title       string        `json:"title"`
	State       string        `json:"state"`
	IsDraft     bool          `json:"is_draft,omitempty"`
	Author      string        `json:"author,omitempty"`
	URL         string        `json:"url,omitempty"`
	HeadRefName string        `json:"head_ref_name,omitempty"`
	BaseRefName string        `json:"base_ref_name,omitempty"`
	UpdatedAtMS int64         `json:"updated_at_ms,omitempty"`
	Checks      []GitHubCheck `json:"checks,omitempty"`
}

// GitHubRun is one recent Actions run. CreatedAtMS is Unix milliseconds.
type GitHubRun struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	DisplayTitle string `json:"display_title,omitempty"`
	Branch       string `json:"branch,omitempty"`
	Status       string `json:"status,omitempty"`
	Conclusion   string `json:"conclusion,omitempty"`
	Event        string `json:"event,omitempty"`
	CreatedAtMS  int64  `json:"created_at_ms,omitempty"`
	URL          string `json:"url,omitempty"`
}

// GitHubIssue is one open issue row. UpdatedAtMS is Unix milliseconds.
type GitHubIssue struct {
	Number      int      `json:"number"`
	Title       string   `json:"title"`
	URL         string   `json:"url,omitempty"`
	Labels      []string `json:"labels,omitempty"`
	Comments    int      `json:"comments"`
	UpdatedAtMS int64    `json:"updated_at_ms,omitempty"`
}

// GitHubSnapshotResult is one host-side read of a repository's GitHub state.
// Repo always describes the checkout the host inspected, even when a fatal
// state stopped the gh reads. ErrCode carries the fatal states the client
// renders specially ("gh_missing", "not_logged_in", "no_remote"); Error is
// the host-specific text for them. The section errors stay in their own
// fields, like github.Snapshot.
type GitHubSnapshotResult struct {
	ProjectID    string             `json:"project_id"`
	Repo         GitHubRepo         `json:"repo"`
	Login        string             `json:"login,omitempty"`
	PR           *GitHubPullRequest `json:"pr,omitempty"`
	Checks       []GitHubCheck      `json:"checks,omitempty"`
	Runs         []GitHubRun        `json:"runs,omitempty"`
	Issues       []GitHubIssue      `json:"issues,omitempty"`
	BranchPushed bool               `json:"branch_pushed,omitempty"`
	PushChecked  bool               `json:"push_checked,omitempty"`
	PRErr        string             `json:"pr_error,omitempty"`
	ChecksErr    string             `json:"checks_error,omitempty"`
	RunsErr      string             `json:"runs_error,omitempty"`
	IssuesErr    string             `json:"issues_error,omitempty"`
	PushErr      string             `json:"push_error,omitempty"`
	ErrCode      string             `json:"error_code,omitempty"`
	Error        string             `json:"error,omitempty"`
}

// FileEntry is one row of a files.list result. Path is project-relative and
// slash-separated, so it can be passed unchanged to a later files.list dir or
// files.read path. Size is the file's size in bytes; it is zero for a
// directory.
type FileEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size"`
}

// FilesListResult is one directory's listing. Path echoes the requested
// project-relative directory, empty for the project root. Entries is one
// level, dirs first and then by name, capped at MaxFilesListEntries.
type FilesListResult struct {
	Path    string      `json:"path"`
	Entries []FileEntry `json:"entries"`
}

// DirEntry is one row of a dir.list result: a name inside the requested
// directory, whether it is a directory (a symlink to one counts), and a
// file's size. The name is a base name; the caller joins it.
type DirEntry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size,omitempty"`
}

// DirListResult is one directory listing of the host's own filesystem.
// Path echoes the resolved absolute directory: an empty request lists the
// host user's home and answers with it. Entries is one level, dirs first
// and then by name, capped at MaxFilesListEntries.
type DirListResult struct {
	Path    string     `json:"path"`
	Entries []DirEntry `json:"entries"`
}

// FilesReadResult is one file's content. Size is the file's size on disk.
// Binary means the first FilesBinarySampleBytes held a NUL byte or was not
// valid UTF-8, in which case Text is empty. Truncated says the file was
// longer than MaxFilesReadBytes, and Text holds its beginning.
type FilesReadResult struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Binary    bool   `json:"binary"`
	Truncated bool   `json:"truncated"`
	Text      string `json:"text"`
}

// ComputerWindow is one capturable window of the Mac. X, Y, W and H are the
// window's frame in display points.
type ComputerWindow struct {
	ID       uint32  `json:"id"`
	PID      int32   `json:"pid"`
	Owner    string  `json:"owner"`
	Name     string  `json:"name"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	W        float64 `json:"w"`
	H        float64 `json:"h"`
	OnScreen bool    `json:"on_screen"`
}

// ComputerPermissions is what macOS lets the desktop do right now.
type ComputerPermissions struct {
	ScreenCapture bool `json:"screen_capture"`
	Accessibility bool `json:"accessibility"`
	PostEvent     bool `json:"post_event"`
}

// ComputerWindowsResult is computer.windows' result.
type ComputerWindowsResult struct {
	Windows     []ComputerWindow    `json:"windows"`
	Permissions ComputerPermissions `json:"permissions"`
	Status      string              `json:"status"`
	Mirrored    *ComputerWindow     `json:"mirrored,omitempty"`
}

// ComputerStateResult is both computer.watch's result and computer.state's
// payload. The server fills Watching per connection: true means that
// connection is receiving the frame stream.
type ComputerStateResult struct {
	Watching    bool                `json:"watching"`
	Mirrored    bool                `json:"mirrored"`
	Window      *ComputerWindow     `json:"window,omitempty"`
	Permissions ComputerPermissions `json:"permissions"`
	Status      string              `json:"status"`
}

// ComputerFrame is one encoded picture inside the Go process. It is never
// JSON-encoded as a whole: the binary frame carries only the header fields
// and the payload bytes. Data is H.264 (AVCC; a keyframe starts with
// length-prefixed SPS and PPS) or JPEG, per MediaType.
type ComputerFrame struct {
	Seq       uint64
	Width     int
	Height    int
	AtMS      int64
	MediaType string
	Keyframe  bool
	Data      []byte
}

// computerFrameHeader is the JSON data of a computer.frame binary event.
type computerFrameHeader struct {
	Seq       uint64 `json:"seq"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	AtMS      int64  `json:"at_ms"`
	MediaType string `json:"media_type"`
	Keyframe  bool   `json:"keyframe"`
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

// ShellAttachResult is shell.attach's reply: the size the host's shell screen
// is drawn at, which the client's terminal takes before it reads the frames.
// A host that cannot stream its shell at all answers unsupported instead, and
// the client keeps the plain-text projection it already watched.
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
	case errors.Is(err, ErrNoWindow):
		return "no_window"
	case errors.Is(err, ErrPermission):
		return "permission"
	case errors.Is(err, ErrUnknownWindow):
		return "bad_request"
	case errors.Is(err, ErrUnknownBlob):
		return "unknown_blob"
	case errors.Is(err, ErrStorageFull):
		return "storage_full"
	case errors.Is(err, ErrBlobInvalid):
		return "bad_request"
	case errors.Is(err, ErrSyncBacklog):
		return "sync_backlog"
	case errors.Is(err, ErrFileInvalid):
		return "bad_request"
	case errors.Is(err, ErrFileNotRegular):
		return ErrorCodeFileNotRegular
	case errors.Is(err, ErrGitRepoInvalid):
		return "bad_request"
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
