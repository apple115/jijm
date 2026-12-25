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

const (
	ALPN = model.ALPN

	ServerVersion = model.ServerVersion

	MaxChatImageBytes = model.MaxChatImageBytes

	MaxChatImages = model.MaxChatImages

	MaxChatAttachments = model.MaxChatAttachments

	MaxChatUploadBytes = model.MaxChatUploadBytes

	MaxShellInputBytes = model.MaxShellInputBytes

	MaxShellTextBytes = model.MaxShellTextBytes

	MaxShellFrameBytes = model.MaxShellFrameBytes

	MaxShellRawBytes = model.MaxShellRawBytes

	MaxShellCols = model.MaxShellCols
	MaxShellRows = model.MaxShellRows

	MaxBlobBytes = model.MaxBlobBytes

	MaxBlobPutChunkBytes = model.MaxBlobPutChunkBytes

	MaxBlobGetBytes = model.MaxBlobGetBytes

	MaxBlobCheckIDs = model.MaxBlobCheckIDs

	MaxFilesListEntries = model.MaxFilesListEntries

	MaxFilesReadBytes = model.MaxFilesReadBytes

	FilesBinarySampleBytes = model.FilesBinarySampleBytes
)

const ErrorCodeFileNotRegular = model.WireCodeFileNotRegular

func ValidDirListPath(raw string) bool {
	return model.ValidDirListPath(raw)
}

var ValidBlobID = core.ValidBlobID

var (
	ErrUnknownChat = model.ErrRemoteUnknownChat

	ErrUnknownProject = model.ErrUnknownProject
	ErrBusy           = model.ErrBusy
	ErrNotReady       = model.ErrNotReady
	ErrStale          = model.ErrStale
	ErrUnknownRun     = model.ErrUnknownRun
	ErrUnsupported    = model.ErrUnsupported
	ErrUnknownImage   = model.ErrUnknownImage

	ErrUnknownBlob = model.ErrUnknownBlob

	ErrStorageFull = model.ErrStorageFull

	ErrBlobInvalid = model.ErrBlobInvalid

	ErrSyncBacklog = model.ErrSyncBacklog

	ErrFileInvalid = model.ErrFileInvalid

	ErrFileNotRegular = model.ErrFileNotRegular

	ErrGitRepoInvalid = model.ErrGitRepoInvalid

	ErrBotInvalid = model.ErrBotInvalid

	ErrChatRefused = model.ErrChatRefused

	ErrChatTitleInvalid = model.ErrChatTitleInvalid
)

type Snapshot = model.RemoteSnapshot

type ChatSummary = model.RemoteChatSummary

type ChatReplyAttention = model.ChatReplyAttention

type ChatPrompt = model.ChatPrompt

type RunSummary = model.RunSummary

type ProjectSummary = model.ProjectSummary

type ProjectBotSummary = model.ProjectBotSummary

type ChatSnapshot = model.ChatSnapshot

type ChatItem = model.ChatItem

type ChatFileRef = model.ChatFileRef

type ChatQuestion = model.ChatQuestion

type ChatQuestionOption = model.ChatQuestionOption

type ChatImageRef = model.ChatImageRef

type ChatAttachmentRef = model.ChatAttachmentRef

type ChatImageResult = model.ChatImageResult

type ChatFileResult = model.ChatFileResult

type ChatImageUpload = model.ChatImageUpload

type ChatAttachmentUpload = model.ChatAttachmentUpload

type BlobCheckResult = model.BlobCheckResult

type BlobPutResult = model.BlobPutResult

type SyncResult = model.SyncResult

type BlobGetResult = model.BlobGetResult

type blobWantedEvent struct {
	IDs []string `json:"ids"`
}

type ChatSettingsChoice = model.ChatSettingsChoice

type ChatSettingsMode = model.ChatSettingsMode

type ChatCommand = model.ChatCommand

type ChatCommandsResult = model.ChatCommandsResult

type ChatSettings = model.ChatSettings

type GitEntry = model.Entry

type GitText = model.Diff

type GitCommitSummary = model.GitCommitSummary

type GitStatusResult = model.StatusResult

type GitFileDiffResult = model.FileDiffResult

type GitFullTextSection = model.GitFullTextSection

type GitFullTextRequest = model.GitFullTextRequest

type GitSectionFullText = model.GitSectionFullText

type GitFullTextResult = model.GitFullTextResult

type GitUntrackedEntry = model.UntrackedEntry

type GitReposResult = model.ReposResult

type GitCommitResult = model.CommitResult

type GitWorktreesResult = model.WorktreesResult

type GitWorktree = model.Worktree

type GitBranchesResult = model.BranchesResult

type GitBranch = model.Branch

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

type TerminalText = model.TerminalText

type ShellStatusResult = model.ShellStatusResult

type ShellTextResult = model.ShellTextResult

type ShellAttachResult = model.ShellAttachResult

type ShellFrame = model.ShellFrame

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

var BotBoardGroupKeys = model.BotBoardGroupKeys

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

const (
	BotBoardRowsPerGroup = model.BotBoardRowsPerGroup

	BotGoalsMax = model.BotGoalsMax

	BotMemoryEntriesMax = model.BotMemoryEntriesMax

	BotMemoryPendingMax    = model.BotMemoryPendingMax
	BotMemoryTombstonesMax = model.BotMemoryTombstonesMax

	BotGoalPlanMax     = model.BotGoalPlanMax
	BotGoalProgressMax = model.BotGoalProgressMax

	BotGoalLinksMax = model.BotGoalLinksMax

	BotBodyMaxBytes = model.BotBodyMaxBytes

	BotResultBudgetBytes = model.BotResultBudgetBytes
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

type BotBoardRow = model.BotBoardRow

type BotBoardGroup = model.BotBoardGroup

type BotBoardResult = model.BotBoardResult

type BotGoalStep = model.BotGoalStep

type BotGoalProgress = model.BotGoalProgress

type BotGoal = model.BotGoal

type BotGoalsResult = model.BotGoalsResult

type BotMemoryEntry = model.BotMemoryEntry

type BotMemoryPending = model.BotMemoryPending

type BotMemoryTombstone = model.BotMemoryTombstone

type BotMemoryResult = model.BotMemoryResult

type BotMemoryEdit = model.BotMemoryEdit

type BotMemorySaved = model.BotMemorySaved

type BotRenameResult = model.BotRenameResult

type BotCreateResult = model.BotCreateResult

type BotOwnerResult = model.BotOwnerResult

type BotDeleteResult = model.BotDeleteResult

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

func botResultTooLarge(result any) bool {
	raw, err := json.Marshal(result)
	if err != nil {
		return true
	}
	return len(raw) > BotResultBudgetBytes
}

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

type chatSettingsEvent struct {
	ChatID   string       `json:"chat_id"`
	Settings ChatSettings `json:"settings"`
}

type chatCommandsEvent struct {
	ChatID string `json:"chat_id"`
	ChatCommandsResult
}

type ChatBtwTurn = model.ChatBtwTurn

type ChatBtwState = model.ChatBtwState

func nonNilChatBtw(v ChatBtwState) ChatBtwState {
	if v.Turns == nil {
		v.Turns = []ChatBtwTurn{}
	}
	return v
}

const (
	ChatActivityLoop = model.ChatActivityLoop
	ChatActivityTodo = model.ChatActivityTodo
	ChatActivityTask = model.ChatActivityTask
)

const (
	ChatActivityPending   = model.ChatActivityPending
	ChatActivityRunning   = model.ChatActivityRunning
	ChatActivityDone      = model.ChatActivityDone
	ChatActivityFailed    = model.ChatActivityFailed
	ChatActivityCancelled = model.ChatActivityCancelled
)

const (
	ChatActivitySourceEngine = model.ChatActivitySourceEngine
	ChatActivitySourceHost   = model.ChatActivitySourceHost
)

type ChatStop = model.ChatStop

type ChatActivity = model.ChatActivity

type ChatAgentStatus = model.ChatAgentStatus

func nonNilChatAgentStatus(v ChatAgentStatus) ChatAgentStatus {
	if v.Activities == nil {
		v.Activities = []ChatActivity{}
	}
	return v
}

func ChatActivityEmpty(v ChatAgentStatus) bool { return len(v.Activities) == 0 }

type chatDeltaEvent struct {
	ChatID           string     `json:"chat_id"`
	BaseVersion      uint64     `json:"base_version"`
	Version          uint64     `json:"version"`
	Upsert           []ChatItem `json:"upsert"`
	Remove           []string   `json:"remove,omitempty"`
	Reset            bool       `json:"reset,omitempty"`
	Truncated        bool       `json:"truncated,omitempty"`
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

	HostAPI int `json:"host_api,omitempty"`

	Domains     uint32 `json:"domains,omitempty"`
	ChatRestart *bool  `json:"chat_restart,omitempty"`

	ChatBlobImages *bool `json:"chat_blob_images,omitempty"`

	ChatAttachments *bool                 `json:"chat_attachments,omitempty"`
	ScreenCast      *screenCastCapability `json:"screen_cast,omitempty"`

	SyncEpoch string `json:"sync_epoch,omitempty"`

	Relay string `json:"relay,omitempty"`
	Room  string `json:"room,omitempty"`
}

type noticeEvent struct {
	Text    string `json:"text"`
	IsError bool   `json:"is_error"`
}

type helloMessage struct {
	T string `json:"t"`
	V int    `json:"v"`

	HV         int              `json:"hv,omitempty"`
	DeviceID   string           `json:"device_id"`
	DeviceName string           `json:"device_name"`
	CNonce     string           `json:"c_nonce"`
	Eph        string           `json:"eph"`
	Proof      string           `json:"proof"`
	Tunnel     *tunnelHello     `json:"tunnel,omitempty"`
	ScreenCast *screenCastHello `json:"screen_cast,omitempty"`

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

type PreviewOpenParams struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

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

	HV     int    `json:"hv,omitempty"`
	SNonce string `json:"s_nonce"`
	Eph    string `json:"eph"`
	Proof  string `json:"proof"`

	Error string `json:"error,omitempty"`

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
