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
	ALPN = model.ALPN
	// ServerVersion is reported in the hello event.
	ServerVersion = model.ServerVersion

	// MaxChatImageBytes caps the raw bytes of one chat.image response. A
	// frame's base64 form expands by 4/3, so 720 KiB becomes 960 KiB, leaving
	// 64 KiB of the 1 MiB frame for the response envelope and AEAD tag.
	MaxChatImageBytes = model.MaxChatImageBytes

	// MaxChatImages caps how many pictures one chat.send may attach. The
	// phone's share sheet sends a handful at a time, and the desktop keeps
	// only in-memory attachments anyway.
	MaxChatImages = model.MaxChatImages

	// MaxChatAttachments caps how many non-image files one chat.send may
	// reference. The bytes themselves travel separately through blob.put.
	MaxChatAttachments = model.MaxChatAttachments

	// MaxChatUploadBytes caps the inline (legacy) decoded bytes of every
	// picture in one chat.send request. Blob references carry no bytes here.
	// Base64 expands by 4/3, so 720 KiB becomes 960 KiB, leaving 64 KiB of
	// the 1 MiB frame for the prompt text, request envelope and AEAD tag.
	MaxChatUploadBytes = model.MaxChatUploadBytes

	// MaxShellInputBytes caps one shell.input's text. A command longer than
	// this is not something a person types on a phone keyboard, and the cap
	// keeps a hostile client from spraying a shell through one request.
	MaxShellInputBytes = model.MaxShellInputBytes

	// MaxShellTextBytes caps one shell event's text. The tail is kept: the
	// prompt and the newest output are what the phone mirrors.
	MaxShellTextBytes = model.MaxShellTextBytes

	// MaxShellFrameBytes caps one shell.frame event's VT data. A frame that
	// starts a client over carries the host's whole scrollback, so it is
	// split into as many consecutive events as it takes: base64 expands by
	// 4/3 and the sealed frame must stay under MaxFrameSize with room for
	// the event envelope. The client's terminal reads the events as one
	// byte stream, so a split changes nothing it shows.
	MaxShellFrameBytes = model.MaxShellFrameBytes

	// MaxShellRawBytes caps one shell.raw or terminal.raw request's bytes. It
	// is the same budget as one shell.input: a client splits what it types or
	// pastes at this bound, and a hostile client cannot spray a shell faster
	// than shell.input lets it. The host's own Conn uses the same bound, so
	// the client never sends a chunk the host would refuse.
	MaxShellRawBytes = model.MaxShellRawBytes

	// MaxShellCols and MaxShellRows bound a size a client may ask the host's
	// screen to take, so a hostile client cannot make the host lay out an
	// absurd grid. They are the host Conn's own bounds.
	MaxShellCols = model.MaxShellCols
	MaxShellRows = model.MaxShellRows

	// MaxBlobBytes caps one attachment's total bytes. The host keeps durable
	// copies of a bound chat's pictures, and one phone screenshot is never
	// anywhere near this; the cap bounds one upload's assembly memory and one
	// hostile client's footprint (spec 8.2/8.4).
	MaxBlobBytes = model.MaxBlobBytes

	// MaxBlobPutChunkBytes caps one blob.put chunk. 512 KiB raw becomes
	// 683 KiB in base64, which still fits MaxFrameSize after the request
	// envelope and AEAD tag (spec 8.3's chunk ceiling).
	MaxBlobPutChunkBytes = model.MaxBlobPutChunkBytes

	// MaxBlobGetBytes caps one blob.get page. 256 KiB raw becomes 341 KiB in
	// base64, so the response always fits one encrypted frame with room for
	// the envelope.
	MaxBlobGetBytes = model.MaxBlobGetBytes

	// MaxBlobCheckIDs caps one blob.check's id list, so the request stays
	// small and the backend's in-memory scan is bounded.
	MaxBlobCheckIDs = model.MaxBlobCheckIDs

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

var ValidBlobID = core.ValidBlobID

// Backend errors are translated to protocol error codes.
var (
	ErrUnknownChat = model.ErrRemoteUnknownChat
	// ErrUnknownProject and ErrNotReady are shared with the host package:
	// a host-backed read and an older fixture answer resolve to the same
	// error, so a caller checks one sentinel.
	ErrUnknownProject = model.ErrUnknownProject
	ErrBusy           = model.ErrBusy
	ErrNotReady       = model.ErrNotReady
	ErrStale          = model.ErrStale
	ErrUnknownRun     = model.ErrUnknownRun
	ErrUnsupported    = model.ErrUnsupported
	ErrUnknownImage   = model.ErrUnknownImage
	// ErrUnknownBlob means blob.get named bytes this host does not hold.
	ErrUnknownBlob = model.ErrUnknownBlob
	// ErrStorageFull maps the blob store's exhausted byte budget onto the
	// wire, so the client can say the host is full instead of failing
	// generically.
	ErrStorageFull = model.ErrStorageFull
	// ErrBlobInvalid means a blob id or page argument is malformed. It
	// travels as bad_request.
	ErrBlobInvalid = model.ErrBlobInvalid
	// ErrSyncBacklog means a sync reply left more queued bytes than one
	// connection may hold. It travels as sync_backlog instead of growing
	// memory at the client's pace.
	ErrSyncBacklog = model.ErrSyncBacklog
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
	ErrBotInvalid = model.ErrBotInvalid
	// ErrChatRefused means the chat may not change the way the caller asked
	// now: it is running, waiting for a person, a bot's own conversation, or a
	// worker run is live. It travels as chat_refused so the phone shows the
	// host's own reason instead of retrying or reporting "internal".
	ErrChatRefused = model.ErrChatRefused
	// ErrChatTitleInvalid means a chat.presentation renamed a chat to an empty
	// or overlong title. It travels as bad_request.
	ErrChatTitleInvalid = model.ErrChatTitleInvalid
)

type Snapshot = model.RemoteSnapshot

type ChatSummary = model.RemoteChatSummary

type ChatReplyAttention = model.ChatReplyAttention

type ChatPrompt = model.ChatPrompt

type ChatPresentation = model.ChatPresentation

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

// blobWantedEvent tells a client which attachment ids the host needs before
// it can run a waiting item (spec 9). The event is additive: clients that do
// not know it ignore it, and a client that holds none of the ids does
// nothing.
type blobWantedEvent struct {
	IDs []string `json:"ids"`
}

type ChatSettingsChoice = model.ChatSettingsChoice

type ChatSettingsMode = model.ChatSettingsMode

type ChatCommand = model.ChatCommand

type ChatCommandsResult = model.ChatCommandsResult

type ChatSettings = model.ChatSettings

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

type TerminalText = model.TerminalText

type ShellStatusResult = model.ShellStatusResult

type ShellTextResult = model.ShellTextResult

type ShellAttachResult = model.ShellAttachResult

type ShellFrame = model.ShellFrame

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

var BotBoardGroupKeys = model.BotBoardGroupKeys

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
	BotBoardRowsPerGroup = model.BotBoardRowsPerGroup
	// BotGoalsMax caps one goals response.
	BotGoalsMax = model.BotGoalsMax
	// BotMemoryEntriesMax caps the entries one memory response carries.
	BotMemoryEntriesMax = model.BotMemoryEntriesMax
	// BotMemoryPendingMax and BotMemoryTombstonesMax bound the other lists.
	BotMemoryPendingMax    = model.BotMemoryPendingMax
	BotMemoryTombstonesMax = model.BotMemoryTombstonesMax
	// BotGoalPlanMax and BotGoalProgressMax bound one goal's lists.
	BotGoalPlanMax     = model.BotGoalPlanMax
	BotGoalProgressMax = model.BotGoalProgressMax
	// BotGoalLinksMax bounds a goal's linked chat and run ids.
	BotGoalLinksMax = model.BotGoalLinksMax
	// BotBodyMaxBytes is how much of one memory entry's body travels.
	BotBodyMaxBytes = model.BotBodyMaxBytes
	// BotResultBudgetBytes is the encoded-response budget. It stays well
	// under MaxFrameSize so the response envelope and the AEAD tag always fit.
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

type ChatBtwTurn = model.ChatBtwTurn

type ChatBtwState = model.ChatBtwState

func nonNilChatBtw(v ChatBtwState) ChatBtwState {
	if v.Turns == nil {
		v.Turns = []ChatBtwTurn{}
	}
	return v
}

// The three things a chat can be doing without the person: work that is
// running now, time that will bring it back, and a plan it is walking.
const (
	ChatActivityLoop = model.ChatActivityLoop // a scheduled or recurring prompt
	ChatActivityTodo = model.ChatActivityTodo // one item of the engine's plan
	ChatActivityTask = model.ChatActivityTask // background command, monitor stream, subagent, hc worker
)

// One lifecycle for every kind, so the chip, the controls and the tests have
// a single set of states to reason about.
const (
	ChatActivityPending   = model.ChatActivityPending // a todo not started, a loop waiting
	ChatActivityRunning   = model.ChatActivityRunning
	ChatActivityDone      = model.ChatActivityDone
	ChatActivityFailed    = model.ChatActivityFailed
	ChatActivityCancelled = model.ChatActivityCancelled
)

// Where an activity comes from: the chat engine's own tools, or a terminal
// this host runs for the chat.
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
