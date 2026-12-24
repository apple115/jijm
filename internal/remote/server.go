package remote

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/quic-go/quic-go"

	"jijm/internal/core"
	"jijm/internal/localsync"
	"jijm/internal/model"
)

const (
	maxHandshakeLine = 4 << 10
	// maxConnections leaves room for stale authenticated connections: after an
	// app switch or kill the old connection lingers for the full idle window
	// (up to two minutes), and the connect race opens one connection per
	// candidate host, so 16 slots can fill up across devices or rapid relaunches.
	maxConnections = 32
	sendQueueSize  = 256
	// maxHandshakeAttempts must accommodate iOS racing all candidate hosts
	// (LAN, Tailscale, IPv6, relay) on every reconnect within a minute.
	maxHandshakeAttempts = 30
	handshakeWindow      = time.Minute

	maxIncomingStreams  = 64
	maxTunnelStreams    = 64
	maxTunnelHandshakes = 120

	// nonceReplayLimit and nonceReplayTTL bound the per-device c_nonce
	// cache. A phone draws a fresh 32-byte nonce for every connect, so this
	// only rejects a hello the relay replayed.
	nonceReplayLimit = 64
	nonceReplayTTL   = 10 * time.Minute

	tunnelDialTimeout = 10 * time.Second
)

var (
	// uiCallTimeout bounds how long a UI-thread RPC waits before returning not_ready.
	uiCallTimeout = 10 * time.Second
	// handshakeTimeout bounds the whole pre-auth phase: accepting the
	// protocol stream, reading hello and writing welcome.
	handshakeTimeout = 5 * time.Second
	// terminalPushInterval is how often a subscribed run's cached terminal
	// text is compared and pushed. It is a variable so tests can shorten it.
	terminalPushInterval = time.Second

	// shellPushInterval bounds how often a watched personal shell is pushed.
	// The screen changes at typing speed, so a few Hz is plenty and keeps a
	// large scrollback from flooding the wire.
	shellPushInterval = 500 * time.Millisecond

	// shellFrameInterval is the least time between two shell.frame events of
	// one attachment. The frames ride Publish's tick, so this is a floor on
	// top of that tick: output written in between coalesces into one frame,
	// which is what keeps a program that redraws every line from sending
	// every line. A variable so tests can drive frames without waiting.
	shellFrameInterval = 50 * time.Millisecond

	// syncReplyQueueBytes bounds the undrained tail of paged sync replies on
	// one connection. A variable so tests can shrink the budget.
	syncReplyQueueBytes = 64 << 20
)

// syncReplyPageBytes is the encoded-message budget of one sync response. The
// response envelope, the AEAD tag and the frame header still leave ample room
// under MaxFrameSize, while a chunk message (~683 KiB) travels alone.
const syncReplyPageBytes = 384 << 10

// maxRunKeys bounds one terminal.keys request. The phone's shortcut bar
// sends one key per tap, so a small cap keeps a malformed or hostile client
// from flooding a worker's terminal through one request.
const maxRunKeys = 8

// runKeyAllowlist is the fixed set of named keys a phone may send. Names are
// protocol tokens, never raw escape bytes, so the desktop alone decides what
// each one types.
var runKeyAllowlist = map[string]bool{
	"enter":  true,
	"esc":    true,
	"tab":    true,
	"up":     true,
	"down":   true,
	"left":   true,
	"right":  true,
	"ctrl+a": true,
	"ctrl+c": true,
	"ctrl+d": true,
	"ctrl+e": true,
	"ctrl+k": true,
	"ctrl+l": true,
	"ctrl+r": true,
	"ctrl+u": true,
	"ctrl+w": true,
	"ctrl+z": true,
}

// validRunKeys reports whether keys is a non-empty, bounded list of names
// the allowlist knows.
func validRunKeys(keys []string) bool {
	if len(keys) < 1 || len(keys) > maxRunKeys {
		return false
	}
	for _, key := range keys {
		if !runKeyAllowlist[key] {
			return false
		}
	}
	return true
}

// validShellSize accepts a terminal size a client asks for, or 0×0 for "the
// size the host's shell already has". Both halves must be given or neither.
func validShellSize(cols, rows int) bool {
	if cols == 0 && rows == 0 {
		return true
	}
	return cols > 0 && cols <= MaxShellCols && rows > 0 && rows <= MaxShellRows
}

// Config configures the mobile listener.
type Config struct {
	// Addr overrides the listen address (host:port). When empty the server
	// listens on all interfaces at Port.
	Addr    string
	Port    int
	ALPN    string
	CertPEM []byte
	KeyPEM  []byte
	Devices []Device
	// Hosts reports the addresses the phone should try on its next
	// reconnect. It is called for each post-auth hello; nil omits the list.
	Hosts func() []string
	// SyncEpoch overrides the random per-process epoch reported in hello.
	// Tests use it to compare epochs deterministically.
	SyncEpoch string
	// TrustedDevice marks a paired device as an explicitly trusted
	// host-to-host link for document sync. A trusted connection may relay ops
	// authored by other devices, like the same-user Unix socket already may;
	// every other paired connection may only push ops authored by the document
	// device it announced in sync.hello. Nil trusts only the Unix socket. It
	// may be called from connection goroutines and must be safe to call
	// concurrently.
	TrustedDevice func(deviceID string) bool
	// Version is the desktop build's version reported in hello. When empty,
	// hello reports ServerVersion, the constant used by callers that do not
	// run a packaged app.
	Version string
	// HostAPI is the host interface version announced in hello. Zero reports
	// model.HostAPIVersion, the version this build implements; a negative
	// value omits the field, which is how a test (or an older build) presents
	// a host the client must ask to upgrade.
	HostAPI int
	// Domains names the panels this host serves. Zero reports every domain
	// this build implements.
	Domains uint32
	// RelayURL and Room report the WSS relay in the hello event and in
	// pairing links. Both empty means direct connections only.
	RelayURL string
	Room     string
	// WorkspaceID, HostID and HostKind are this host's document identity.
	// Pairing links carry them so a phone joins the existing workspace
	// instead of minting another one (spec 8.1). All empty keeps the old
	// link shape for fixtures that do not run the document layer.
	WorkspaceID string
	HostID      string
	HostKind    string
	// Logf receives connection diagnostics. It is optional; nil discards them.
	// Callers must never pass PSK or certificate material.
	Logf              func(format string, args ...any)
	OnPublishInterest func()
	OnDeviceSeen      func()
}

type PublishSource interface {
	Snapshot() Snapshot
	Chat(chatID string) (ChatSnapshot, error)
	ChatSettings(chatID string) (ChatSettings, error)
	Terminal(runID string) (TerminalText, bool)
	RequestTerminal(runID string)
	ShellState() ShellStatusResult
	ShellText() ShellTextResult
}

type publishFrames interface {
	Frame(connID, runID string) (ShellFrame, bool)
}

// Backend is implemented by the desktop App. Except for the Git and Files
// reads and ChatImage, its methods run on the UI thread and must only read
// in-memory state or start asynchronous work. GitStatus, GitDiff and a
// GitCommitBackend's GitCommit block for up to ~45s; FilesList and FilesRead
// read the host's disk; ChatImage reads a file and may re-encode it. All of
// them must be called from a background goroutine; their implementations
// post the chat or project lookup to the UI thread themselves.
type Backend interface {
	Snapshot() Snapshot
	Chat(chatID string) (ChatSnapshot, error)
	ChatSettings(chatID string) (ChatSettings, error)
	SetChatModel(chatID, value string) error
	SetChatEffort(chatID, value string) error
	SetChatPermission(chatID, value string) error
	SetChatEngine(chatID, value string) error
	SubscribeChat(chatID string) error
	Send(chatID, text, itemID string, images []ChatImageUpload, attachments []ChatAttachmentUpload) error
	NewChat(projectID string) (string, error)
	ResolveApproval(chatID string, permissionID int, allow bool) error
	AnswerQuestion(chatID string, permissionID int, answers map[string]string) error
	Interrupt(runID string) error
	// InterruptChat interrupts the current turn of one chat's own sidecar,
	// leaving its workers alive. It is the remote equivalent of the
	// desktop's stop control; Interrupt only interrupts a worker run.
	InterruptChat(chatID string) error
	SendRunKeys(runID string, keys []string) error
	Terminal(runID string) (TerminalText, bool)
	RequestTerminal(runID string)
	ChatImage(chatID, itemID string, index int) (ChatImageResult, error)
	// The personal shell methods project the "open shell" drawer: its state,
	// its plain-text screen, and writes to the same pty a desktop keystroke
	// reaches. They are not an ANSI/attach terminal.
	ShellState() ShellStatusResult
	ShellStart() error
	ShellRestart() error
	ShellText() ShellTextResult
	ShellInput(text string, enter bool) error
	ShellKeys(keys []string) error
	// Sync handles one batch of the local-first sync protocol for an
	// authenticated device and returns the messages to send back. The server
	// passes the device id from the connection's PSK handshake, never one
	// from the request body.
	Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error)
	// BlobCheck reports which of ids this host does not hold. The ids are
	// already validated as lowercase hex SHA-256.
	BlobCheck(ids []string) ([]string, error)
	// BlobPut stores one complete blob whose SHA-256 is id. The server has
	// assembled and size-checked the chunk transfer; the backend verifies
	// the content address and writes atomically. A full store answers
	// ErrStorageFull.
	BlobPut(id string, data []byte) error
	// BlobGet returns up to max bytes of one blob starting at offset, plus
	// the next offset and whether the blob ended. max is already clamped to
	// MaxBlobGetBytes. A missing blob answers ErrUnknownBlob.
	BlobGet(id string, offset int64, max int) (BlobGetResult, error)
}

// SyncPolicyBackend is an optional Backend capability. Document sync keeps one
// engine per authenticated device, and the server sets that engine's policy
// from the connection before every batch: the host epoch to stamp and require,
// whether this is the same-user Unix socket or an explicitly trusted
// host-to-host link, and whether authored ops must belong to the connection's
// document device. A backend that does not implement it keeps the zero policy
// (no epoch, authors unbound).
type SyncPolicyBackend interface {
	SetSyncPolicy(deviceID string, policy localsync.Policy)
}

// ConcurrentSyncBackend is an optional capability for thread-safe document
// sync backends that manage their own locking and can run off the UI thread.
type ConcurrentSyncBackend interface {
	SyncWithPolicy(deviceID string, policy localsync.Policy, messages []localsync.Message) ([]localsync.Message, error)
}

// WorkspaceIdentityProvider is implemented by a Backend that can report its
// live document identity. PairingURI asks it on every call because a host can
// adopt a peer's workspace after the listener cached Config.WorkspaceID at
// startup (spec 7.2); a link built from the stale cache would name a
// workspace the host no longer belongs to.
type WorkspaceIdentityProvider interface {
	WorkspaceIdentity() (workspaceID, hostID, hostKind string)
}

// BotBackend is implemented by a Backend that can project one project's bot
// surface: its deterministic board, its goals and its curated memory. It is
// optional so a minimal Backend (a fixture that serves canned chats) still
// satisfies Backend; such a backend answers bot.* with unsupported, and a
// client shows one disabled state instead of probing.
//
// All three methods are read-only: they never write memory, goals or chat
// state, so a phone can refresh them freely. They are cheap enough to run on
// the UI thread through callUI exactly like chat.open: the board is derived
// from in-memory chats and runs, and the goals and memory reads touch only the
// small Markdown/JSON files under the settings directory. A project the host
// does not know, or one with no bot chat, answers ErrUnknownProject; an empty
// project id is refused before the call as bad_request.
//
// Renaming is a write, so it is BotRenamer, a separate optional interface: a
// backend that only reads still serves the board, goals and memory.
//
// The bot id is optional so the pre-multi-bot wire (bot.board/goals/memory
// carry only project_id until P2 adds bot_id) still compiles against this
// interface; an omitted id means the project's primary bot.
type BotBackend interface {
	BotBoard(projectID string, botID ...string) (BotBoardResult, error)
	BotGoals(projectID string, botID ...string) (BotGoalsResult, error)
	BotMemory(projectID string, botID ...string) (BotMemoryResult, error)
}

type BotMemoryEditor interface {
	EditBotMemory(BotMemoryEdit, bool) (BotMemorySaved, error)
}

// BotRenamer is implemented by a Backend that can rename a project's bot.
// It is optional so a read-only backend (or an older fixture) still answers
// unsupported without failing to compile.
type BotRenamer interface {
	RenameBot(chatID, name string) (BotRenameResult, error)
}

// BotCreator is implemented by a Backend that can create a standalone Bot. An
// empty project id creates the bot without an assignment.
type BotCreator interface {
	CreateProjectBot(projectID, name, instructions, model string) (BotCreateResult, error)
}

// BotOwnerSetter is implemented by a Backend that can assign or clear one
// project's owner bot. Both ids empty clears the assignment.
type BotOwnerSetter interface {
	SetBotOwner(projectID, homeID, botID string) (BotOwnerResult, error)
}

// BotDeleter is implemented by a Backend that can remove a standalone bot
// home, unassign its projects and archive its chats.
type BotDeleter interface {
	DeleteBot(homeID, botID string) (BotDeleteResult, error)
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

// NewChatParams carries client-supplied metadata for creating or idempotently
// adopting a chat row. Empty ChatID lets the host generate an id.
type NewChatParams struct {
	ProjectID string
	ChatID    string
	Title     string
	AutoTitle *bool
	Settings  *NewChatSettings
}

// ClientChatCreator is implemented by a Backend that can adopt a
// client-generated chat id idempotently.
type ClientChatCreator interface {
	CreateChat(params NewChatParams) (string, error)
}

// ChatCommandsBackend is implemented by a Backend that can project and
// refresh one chat's slash-command discovery. It is optional: an older or
// minimal backend answers chat.commands with unsupported, and a lockstep
// client shows that reason instead of probing.
//
// Both methods are called on the UI thread: ChatCommandsSnapshot through
// callUI on Publish's every tick and RefreshChatCommands once per request.
// Snapshot must therefore be cheap and read-only; it only reads in-memory
// discovery state, exactly like ChatSettings. Refresh is allowed to start
// asynchronous work (the sidecar that answers with a commands frame) and
// returns as soon as it has asked; the server polls Snapshot for the answer.
// A chat the host does not know answers ErrUnknownChat.
type ChatCommandsBackend interface {
	// ChatCommandsSnapshot is one chat's current discovery state: the loaded
	// list, the last good cache, the readable error and the revision of the
	// attempt it describes.
	ChatCommandsSnapshot(chatID string) (ChatCommandsResult, error)
	// RefreshChatCommands asks the host to rediscover the chat's commands.
	// It is a no-op while an attempt is already in flight.
	RefreshChatCommands(chatID string) error
}

// ProjectCommandsBackend is implemented by a Backend that can project and
// refresh slash-command discovery scoped by (projectID, engine) when a chat
// does not yet exist on the host or has no chat-specific session.
type ProjectCommandsBackend interface {
	ProjectCommandsSnapshot(projectID, engine string) (ChatCommandsResult, error)
	RefreshProjectCommands(projectID, engine string) error
}

// ChatBtwBackend is implemented by a Backend that serves ephemeral /btw
// side-query sessions for open chats. All methods run on the UI thread.
type ChatBtwBackend interface {
	ChatBtwSnapshot(chatID string) (ChatBtwState, error)
	SendChatBtw(chatID, text string) error
	InterruptChatBtw(chatID string) error
	CloseChatBtw(chatID string) error
}

// ChatAgentStatusBackend is implemented by a Backend that projects native
// engine status (loops, todos, subagents) for open chats. Runs on the UI thread.
type ChatAgentStatusBackend interface {
	ChatAgentStatusSnapshot(chatID string) (ChatAgentStatus, error)
}

type ChatVersionBackend interface {
	ChatVersion(chatID string) uint64
}

type chatCaptureBackend interface {
	CaptureChat(chatID string) (ChatSnapshot, func([]ChatItem), error)
}

// ChatFileBackend is optionally implemented by a Backend to resolve and read
// file, directory, or image references from a chat message.
type ChatFileBackend interface {
	ChatFile(chatID, refPath string) (ChatFileResult, error)
}

// ChatReadBackend is optionally implemented by a Backend that owns per-chat
// unread state across connected clients. Calling MarkChatRead clears the
// chat's unread bit on the host so every connected client turns gray together.
type ChatReadBackend interface {
	MarkChatRead(chatID string) error
}

// ChatPresentationBackend is optionally implemented by a Backend that owns the
// fields a chat row shows. chat.presentation carries a phone's archive and
// rename requests, and the backend keeps the one policy the desktop applies,
// so a refused archive answers with the host's own reason instead of the
// client's guess at one.
type ChatPresentationBackend interface {
	UpdateChatPresentation(chatID string, want ChatPresentation) error
}

func captureChat(backend PublishSource, chatID string) (ChatSnapshot, func([]ChatItem), error) {
	if capturer, ok := backend.(chatCaptureBackend); ok {
		return capturer.CaptureChat(chatID)
	}
	chat, err := backend.Chat(chatID)
	return chat, nil, err
}

// ShellBackend is implemented by a Backend that can stream the personal
// shell's terminal itself instead of its plain text. It is optional: a host
// without it answers shell.attach with unsupported, and a lockstep client
// shows that reason. shell.watch stays the state (and the phone's text)
// projection every host serves.
//
// All of its methods run on the UI thread through callUI, because the
// terminal they touch is the one the desktop's own drawer draws.
//
// ShellAttach starts (or starts over) one client's mirror of the host's
// shell screen and reports the size it is drawn at. id names the connection
// that asked: one connection attaches once, and a second attach on it starts
// its mirror over. ShellFrame returns what brings that client's terminal to
// what the host shows now and reports false when nothing changed. ShellRaw
// writes input bytes to the shell's pty. ShellResize asks the host's screen to
// take a size. ShellDetach frees one client's mirror once its connection is
// gone, so a host does not hold a mirror for a phone that stopped watching.
type ShellBackend interface {
	ShellAttach(id string, cols, rows int) (ShellAttachResult, error)
	ShellFrame(id string) (ShellFrame, bool)
	ShellRaw(data []byte) error
	ShellResize(cols, rows int) error
	ShellDetach(id string)
}

// RunTerminalBackend is implemented by a Backend that can stream one run's
// terminal screen as VT frames, exactly as ShellBackend streams the personal
// shell. It is optional: a host without it answers terminal.attach with
// unsupported, and the client shows one disabled state instead of probing.
//
// RunTerminalAttach starts (or starts over) one client's attachment to a run's
// terminal and reports the size the screen is drawn at; id names the connection
// that asked. RunTerminalFrame returns what brings that client's screen to what
// the host shows now, and reports false when nothing changed. A frame with
// Closed set ends the client's screen. RunTerminalRaw writes input bytes to the
// run's pty, RunTerminalResize asks the host's screen to take a size, and
// RunTerminalDetach frees one attachment.
type RunTerminalBackend interface {
	RunTerminalAttach(id, runID string, cols, rows int) (ShellAttachResult, error)
	RunTerminalFrame(id, runID string) (ShellFrame, bool)
	RunTerminalRaw(id, runID string, data []byte) error
	RunTerminalResize(id, runID string, cols, rows int) error
	RunTerminalDetach(id, runID string)
}

// The fixed vocabularies the setters accept. They mirror the desktop app's
// effortChoices and permissionModeChoices; the wire rejects anything else.
var (
	effortValues         = []string{"", "low", "medium", "high", "xhigh", "max"}
	permissionModeValues = []string{"dontAsk", "default", "acceptEdits", "plan", "auto", "bypassPermissions"}
)

func validEffortValue(value string) bool {
	for _, choice := range effortValues {
		if value == choice {
			return true
		}
	}
	return false
}

func validPermissionModeValue(value string) bool {
	for _, choice := range permissionModeValues {
		if value == choice {
			return true
		}
	}
	return false
}

func validEngineValue(value string) bool {
	switch value {
	case "claude", "agy", "codex", "pi":
		return true
	default:
		return false
	}
}

// validChatItemID accepts a phone's document item id: a bounded, printable
// token the chat document can store as a key. The phone mints 16 lowercase
// hex characters today; the wider set keeps room for other client ids.
func validChatItemID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == ':', r == '.':
		default:
			return false
		}
	}
	return true
}

func validClientChatID(id string) bool { return core.IsHexID(id, 8) }

const (
	clientMsgSeenTTL   = 24 * time.Hour
	clientMsgSeenLimit = 2048
)

func (s *Server) isClientMsgSeen(chatID, msgID string) bool {
	if msgID == "" {
		return false
	}
	key := chatID + "\x00" + msgID
	s.mu.Lock()
	defer s.mu.Unlock()
	ts, ok := s.sentClientMsgs[key]
	if !ok {
		return false
	}
	if time.Since(ts) > clientMsgSeenTTL {
		delete(s.sentClientMsgs, key)
		return false
	}
	return true
}

func (s *Server) markClientMsgSeen(chatID, msgID string) {
	if msgID == "" {
		return
	}
	now := time.Now()
	key := chatID + "\x00" + msgID
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sentClientMsgs == nil {
		s.sentClientMsgs = make(map[string]time.Time)
	}
	if len(s.sentClientMsgs) >= clientMsgSeenLimit {
		cutoff := now.Add(-clientMsgSeenTTL)
		for k, ts := range s.sentClientMsgs {
			if ts.Before(cutoff) {
				delete(s.sentClientMsgs, k)
			}
		}
		if len(s.sentClientMsgs) >= clientMsgSeenLimit {
			clear(s.sentClientMsgs)
		}
	}
	s.sentClientMsgs[key] = now
}

// chatSendError returns the bad_request message for a chat.send that the
// desktop cannot accept, or "" when the turn is valid. Blob references carry
// no bytes here; legacy inline pictures still keep the decoded byte total
// within the one-frame base64 budget.
func chatSendError(text string, images []ChatImageUpload, attachments []ChatAttachmentUpload) string {
	if len(images) > MaxChatImages {
		return fmt.Sprintf("at most %d images per message", MaxChatImages)
	}
	if len(attachments) > MaxChatAttachments {
		return fmt.Sprintf("at most %d attachments per message", MaxChatAttachments)
	}
	if strings.TrimSpace(text) == "" && len(images) == 0 && len(attachments) == 0 {
		return "text, images or attachments required"
	}
	for i, attachment := range attachments {
		if !ValidBlobID(attachment.BlobID) {
			return fmt.Sprintf("attachment %d has invalid blob id", i+1)
		}
		if strings.TrimSpace(attachment.Name) == "" {
			return fmt.Sprintf("attachment %d has no name", i+1)
		}
	}
	total := 0
	for i, img := range images {
		switch img.MediaType {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
		default:
			return fmt.Sprintf("image %d has unsupported media type", i+1)
		}
		if img.BlobID != "" {
			if !ValidBlobID(img.BlobID) {
				return fmt.Sprintf("image %d has invalid blob id", i+1)
			}
			if len(img.Data) > 0 {
				return fmt.Sprintf("image %d has both blob_id and data", i+1)
			}
			continue
		}
		if len(img.Data) == 0 {
			return fmt.Sprintf("image %d has no data", i+1)
		}
		total += len(img.Data)
	}
	if total > MaxChatUploadBytes {
		return fmt.Sprintf("images exceed %d KiB", MaxChatUploadBytes>>10)
	}
	return ""
}

// maxGitTextBytes caps one GitText so a status or diff response always fits
// one encrypted frame. A diff result carries two sections, so even both at
// the cap stay well under MaxFrameSize.
const maxGitTextBytes = 300 << 10

// clampGitText cuts text over the cap at a UTF-8 boundary and marks it.
func clampGitText(t GitText) GitText {
	if len(t.Text) <= maxGitTextBytes {
		return t
	}
	cut := maxGitTextBytes
	for cut > 0 && !utf8.RuneStart(t.Text[cut]) {
		cut--
	}
	t.Text = t.Text[:cut]
	t.Truncated = true
	return t
}

// nonNilGitStatus makes the list fields arrays even for a backend that left
// them nil, so the client never decodes null into a non-optional list.
func nonNilGitStatus(result GitStatusResult) GitStatusResult {
	if result.Entries == nil {
		result.Entries = []GitEntry{}
	}
	if result.Log == nil {
		result.Log = []GitCommitSummary{}
	}
	result.Stat = clampGitText(result.Stat)
	return result
}

// gitDiffResultFits reports whether one file diff encodes inside one frame.
func gitDiffResultFits(result GitFileDiffResult) bool {
	raw, err := json.Marshal(result)
	return err == nil && len(raw) <= maxFilesResultBytes
}

// clampGitDiffResult applies the per-section text cap to one file diff and
// then bounds the whole encoded result. A whole-tree read can carry many
// untracked entries, each under the per-text cap, and the total would still
// encode past one frame; Seal would drop the reply and the panel would wait
// out the read timeout. Dropping the trailing entries keeps the answer
// deliverable, and Truncated tells the panel to say so.
func clampGitDiffResult(result GitFileDiffResult) GitFileDiffResult {
	result.Staged = clampGitText(result.Staged)
	result.Work = clampGitText(result.Work)
	for i := range result.UntrackedEntries {
		result.UntrackedEntries[i].Diff = clampGitText(result.UntrackedEntries[i].Diff)
	}
	if gitDiffResultFits(result) {
		return result
	}
	result.Truncated = true
	entries := result.UntrackedEntries
	result.UntrackedEntries = []GitUntrackedEntry{}
	best := 0
	lo, hi := 0, len(entries)
	for lo <= hi {
		mid := (lo + hi) / 2
		candidate := result
		candidate.UntrackedEntries = entries[:mid]
		if gitDiffResultFits(candidate) {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	result.UntrackedEntries = append([]GitUntrackedEntry{}, entries[:best]...)
	// The two diff texts alone can still encode past the frame once JSON
	// escapes them. Cut the longer one until the whole result fits; an empty
	// result always does, so this terminates.
	for !gitDiffResultFits(result) {
		switch {
		case len(result.Work.Text) > 0 && len(result.Work.Text) >= len(result.Staged.Text):
			result.Work.Text = cutGitTextAt(result.Work.Text, len(result.Work.Text)/2)
			result.Work.Truncated = true
		case len(result.Staged.Text) > 0:
			result.Staged.Text = cutGitTextAt(result.Staged.Text, len(result.Staged.Text)/2)
			result.Staged.Truncated = true
		default:
			result.UntrackedEntries = []GitUntrackedEntry{}
			return result
		}
	}
	return result
}

// cutGitTextAt cuts text to at most size bytes on a UTF-8 boundary.
func cutGitTextAt(text string, size int) string {
	if size >= len(text) {
		return text
	}
	if size < 0 {
		size = 0
	}
	for size > 0 && !utf8.RuneStart(text[size]) {
		size--
	}
	return text[:size]
}

// clampGitCommitResult applies the one-section text cap to a commit patch.
func clampGitCommitResult(result GitCommitResult) GitCommitResult {
	result.Patch = clampGitText(result.Patch)
	return result
}

// gitCommitHashOK reports whether hash is a plain commit id rather than an
// argv element: hex only, and long enough to name a commit. CommitDiff passes
// it to git, so a leading "--" must never reach the command line.
func gitCommitHashOK(hash string) bool {
	if len(hash) < 4 || len(hash) > 64 {
		return false
	}
	for _, r := range hash {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') {
			continue
		}
		return false
	}
	return true
}

// maxFilesResultBytes leaves room for the response envelope, the AEAD tag
// and the frame header inside one encrypted frame.
const maxFilesResultBytes = MaxFrameSize - aeadTagSize - 1024

// clampGitRepos keeps a discovery result inside one encrypted frame. The
// backend bounds the walk, but long paths can still encode past the frame;
// dropping the tail keeps the answer deliverable and marks it limited.
func clampGitRepos(result GitReposResult) GitReposResult {
	if result.Paths == nil {
		result.Paths = []string{}
	}
	raw, err := json.Marshal(result)
	if err == nil && len(raw) <= maxFilesResultBytes {
		return result
	}
	best := GitReposResult{
		ProjectID: result.ProjectID, Root: result.Root,
		Paths: []string{}, Limited: true, Error: result.Error,
	}
	lo, hi := 0, len(result.Paths)
	for lo <= hi {
		mid := (lo + hi) / 2
		candidate := GitReposResult{
			ProjectID: result.ProjectID, Root: result.Root,
			Paths: result.Paths[:mid], Limited: true, Error: result.Error,
		}
		if candidate.Paths == nil {
			candidate.Paths = []string{}
		}
		raw, err := json.Marshal(candidate)
		if err == nil && len(raw) <= maxFilesResultBytes {
			best = candidate
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return best
}

// clampFilesList keeps a listing inside one encrypted frame. The backend caps
// the list at MaxFilesListEntries, but 2000 entries with very long names can
// still encode past the frame, and Seal would silently drop the response.
// Dropping the tail keeps the request answerable; entries stays an array so
// the client never decodes null into a list.
func clampFilesList(result FilesListResult) FilesListResult {
	if result.Entries == nil {
		result.Entries = []FileEntry{}
	}
	raw, err := json.Marshal(result)
	if err == nil && len(raw) <= maxFilesResultBytes {
		return result
	}
	best := FilesListResult{Path: result.Path, Entries: []FileEntry{}}
	lo, hi := 0, len(result.Entries)
	for lo <= hi {
		mid := (lo + hi) / 2
		candidate := FilesListResult{Path: result.Path, Entries: result.Entries[:mid]}
		if candidate.Entries == nil {
			candidate.Entries = []FileEntry{}
		}
		raw, err := json.Marshal(candidate)
		if err == nil && len(raw) <= maxFilesResultBytes {
			best = candidate
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return best
}

// clampDirList keeps a directory listing inside one encrypted frame. The
// backend caps the list at MaxFilesListEntries, but long names can still
// encode past the frame; dropping the tail keeps the answer deliverable.
func clampDirList(result DirListResult) DirListResult {
	if result.Entries == nil {
		result.Entries = []DirEntry{}
	}
	raw, err := json.Marshal(result)
	if err == nil && len(raw) <= maxFilesResultBytes {
		return result
	}
	best := DirListResult{Path: result.Path, Entries: []DirEntry{}}
	lo, hi := 0, len(result.Entries)
	for lo <= hi {
		mid := (lo + hi) / 2
		candidate := DirListResult{Path: result.Path, Entries: result.Entries[:mid]}
		if candidate.Entries == nil {
			candidate.Entries = []DirEntry{}
		}
		raw, err := json.Marshal(candidate)
		if err == nil && len(raw) <= maxFilesResultBytes {
			best = candidate
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return best
}

// clampFilesRead keeps a file read inside one encrypted frame. The backend
// caps Text at MaxFilesReadBytes, but JSON escaping of control-heavy text can
// expand it several times over the frame. Cutting the text and marking it
// truncated keeps the response deliverable instead of letting Seal drop it.
func clampFilesRead(result FilesReadResult) FilesReadResult {
	for {
		raw, err := json.Marshal(result)
		if err == nil && len(raw) <= maxFilesResultBytes {
			return result
		}
		if len(result.ImageData) > 0 {
			result.ImageData = nil
			result.ImageMediaType = ""
			result.Binary = true
			continue
		}
		if err != nil || result.Text == "" {
			return result
		}
		cut := len(result.Text) * 3 / 4
		for cut > 0 && !utf8.RuneStart(result.Text[cut]) {
			cut--
		}
		result.Text = result.Text[:cut]
		result.Truncated = true
	}
}

func clampChatFileResult(result ChatFileResult) ChatFileResult {
	if len(result.ImageData) > MaxChatImageBytes {
		result.ImageData = nil
		result.ImageMediaType = ""
		result.ImageWidth = 0
		result.ImageHeight = 0
		result.Binary = true
	}
	for {
		raw, err := json.Marshal(result)
		if err == nil && len(raw) <= maxFilesResultBytes {
			return result
		}
		if len(result.ImageData) > 0 {
			result.ImageData = nil
			result.ImageMediaType = ""
			result.ImageWidth = 0
			result.ImageHeight = 0
			result.Binary = true
			continue
		}
		if len(result.Entries) > 0 {
			result.Entries = result.Entries[:len(result.Entries)/2]
			result.Truncated = true
			continue
		}
		if len(result.Candidates) > 0 {
			result.Candidates = result.Candidates[:len(result.Candidates)/2]
			result.Truncated = true
			continue
		}
		if err != nil || result.Text == "" {
			return result
		}
		cut := len(result.Text) * 3 / 4
		for cut > 0 && !utf8.RuneStart(result.Text[cut]) {
			cut--
		}
		result.Text = result.Text[:cut]
		result.Truncated = true
	}
}

// Server is the QUIC listener embedded in the desktop app.
type Server struct {
	casting atomic.Pointer[conn]
	cfg     Config
	backend Backend
	sshLogs SSHLogsPort
	post    func(func())

	mu   sync.Mutex
	ln   *quic.Listener
	addr net.Addr
	// localLn is the same-user Unix socket listener, independent of the QUIC
	// listener so a host can serve its GUI while mobile access is disabled.
	localLn     *localListener
	localUID    atomic.Uint32
	conns       map[*conn]struct{}
	connChanges chan struct{}
	// quicConns are the live QUIC connections. Streams close themselves, so
	// Stop closes the transports through this set instead.
	quicConns            map[*quic.Conn]struct{}
	tunnels              map[*tunnelConn]struct{}
	tunnelTimes          map[string][]time.Time
	tunnelStreamLimit    int
	tunnelHandshakeLimit int
	incomingStreamLimit  int
	previewProxies       *previewProxyManager
	previewBindIP        string
	devices              []Device
	handshakeTimes       map[string][]time.Time
	nonces               map[string][]nonceRecord
	sentClientMsgs       map[string]time.Time
	closed               bool

	// seen keeps the last chat projection pushed to each device per chat, and
	// the version the device last acknowledged, so a phone that comes back to
	// a chat can receive a delta instead of the whole thread only when it
	// provably holds the state the delta is based on. touched orders the
	// entries for eviction when a device has more than maxChatSeenChats known
	// chats or more than maxChatSeenDevices devices connect.
	seen      map[seenKey]deviceChatSeen
	seenSeq   uint64
	syncEpoch string

	publishMu    sync.Mutex
	lastChats    listCache
	lastRuns     listCache
	lastProjects listCache

	// sealFailures counts frames dropped when sealing returned nil, an
	// oversize plaintext or an exhausted nonce. The projection's byte
	// budgets keep normal traffic under the cap, so a nonzero value means
	// a producer exceeded them.
	sealFailures atomic.Uint64

	// connSeq gives each serveConn a short id for diagnostic logs.
	connSeq atomic.Uint64

	// legacySingleStream makes the welcome look like the one an older host
	// sent, which never offered a second stream. Tests use it to pin the
	// client's fallback; production never sets it.
	legacySingleStream bool
}

type listCache struct {
	body  []byte
	frame []byte
}

// maxChatSeenDevices bounds the number of devices in the resume map. A phone
// normally reconnects from the same device ID, so sixteen entries cover a
// household many times over without letting stale devices pin memory forever.
const maxChatSeenDevices = 16

// maxChatSeenChats bounds how many chats one device keeps a projection for.
// The phone shows a stale thread until the reply to chat.open arrives, so the
// chats someone tabbed through recently are exactly the ones worth resuming.
const maxChatSeenChats = 4

// seenKey addresses one device's stored projection for one chat.
type seenKey struct {
	deviceID string
	chatID   string
}

// deviceChatSeen is the last chat projection pushed to one device for one
// chat. delta is true once the device has identified itself as delta-aware,
// either by sending a non-empty sync_epoch or by acknowledging a projection;
// devices that never do keep receiving full snapshots. version is the send
// watermark, which says what the server pushed, not what the device holds.
// acked is the last version the device confirmed applying through chat.ack,
// and ackSeen separates a device that has never acked (an older client, whose
// send watermark remains the resume rule) from one whose ack is simply behind.
type deviceChatSeen struct {
	version          uint64
	acked            uint64
	ackSeen          bool
	items            []ChatItem
	truncated        bool
	delta            bool
	touched          uint64
	observedRepo     string
	observedWorktree string
	observedRev      uint64
}

// WithSSHLogs gives the server its ssh resource store. Composition
// roots inject the internal/sshlogs implementation; without one the
// ssh.* methods answer as not configured.
func (s *Server) WithSSHLogs(port SSHLogsPort) *Server {
	s.sshLogs = port
	return s
}

// New creates a server. Nothing is bound until Start.
func New(cfg Config, backend Backend, post func(func())) *Server {
	if cfg.ALPN == "" {
		cfg.ALPN = ALPN
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if post == nil {
		post = func(fn func()) { fn() }
	}
	epoch := cfg.SyncEpoch
	if epoch == "" {
		epoch = newSyncEpoch()
	}
	return &Server{
		cfg:            cfg,
		backend:        backend,
		post:           post,
		conns:          map[*conn]struct{}{},
		connChanges:    make(chan struct{}, 1),
		previewProxies: newPreviewProxyManager(),
		devices:        append([]Device(nil), cfg.Devices...),
		handshakeTimes: map[string][]time.Time{},
		nonces:         map[string][]nonceRecord{},
		seen:           map[seenKey]deviceChatSeen{},
		syncEpoch:      epoch,
	}
}

// logf writes one diagnostic line through the configured logger, or drops it
// when none is configured. The logger owns serialization across goroutines.
func (s *Server) logf(format string, args ...any) {
	if s == nil || s.cfg.Logf == nil {
		return
	}
	s.cfg.Logf(format, args...)
}

// newSyncEpoch returns a random 8-byte hex token identifying this process.
func newSyncEpoch() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(buf[:])
}

// Start binds the QUIC listener and begins accepting connections.
func (s *Server) Start() error {
	if s == nil {
		return errors.New("remote: nil server")
	}
	s.mu.Lock()
	if s.ln != nil {
		s.mu.Unlock()
		s.logf("start failed: server already started")
		return errors.New("remote: server already started")
	}
	port := s.cfg.Port
	if port == 0 {
		port = DefaultPort
	}
	if port < MinPort || port > MaxPort {
		s.mu.Unlock()
		s.logf("start failed: port %d out of range", port)
		return fmt.Errorf("remote: port %d out of range", port)
	}
	if len(s.cfg.CertPEM) == 0 || len(s.cfg.KeyPEM) == 0 {
		s.mu.Unlock()
		s.logf("start failed: no certificate configured")
		return errors.New("remote: server has no certificate")
	}
	tlsConfig, err := NewTLSConfig(s.cfg.CertPEM, s.cfg.KeyPEM)
	if err != nil {
		s.mu.Unlock()
		s.logf("start failed: tls: %v", err)
		return err
	}
	tlsConfig.NextProtos = []string{s.cfg.ALPN}
	addr := s.cfg.Addr
	if addr == "" {
		addr = fmt.Sprintf(":%d", port)
	}
	streamLimit := s.incomingStreamLimit
	if streamLimit <= 0 {
		streamLimit = maxIncomingStreams
	}
	ln, err := quic.ListenAddr(addr, tlsConfig, &quic.Config{
		HandshakeIdleTimeout: handshakeTimeout,
		MaxIdleTimeout:       120 * time.Second,
		KeepAlivePeriod:      10 * time.Second,
		MaxIncomingStreams:   int64(streamLimit),
	})
	if err != nil {
		s.mu.Unlock()
		s.logf("start failed: listen %s: %v", addr, err)
		return err
	}
	s.ln = ln
	s.addr = ln.Addr()
	s.closed = false
	boundAddr := s.addr
	deviceCount := len(s.devices)
	s.mu.Unlock()
	s.logf("start: listening on %s devices=%d", boundAddr, deviceCount)
	go s.acceptLoop(ln)
	return nil
}

// Stop closes the listener and every active connection. It is idempotent.
func (s *Server) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	ln := s.ln
	s.ln = nil
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	transports := make([]*quic.Conn, 0, len(s.quicConns))
	for qconn := range s.quicConns {
		transports = append(transports, qconn)
	}
	s.quicConns = nil
	tunnels := make([]*tunnelConn, 0, len(s.tunnels))
	for t := range s.tunnels {
		tunnels = append(tunnels, t)
	}
	s.tunnels = nil
	localLn := s.localLn
	s.localLn = nil
	s.mu.Unlock()
	s.logf("stop: closing listener, %d connections and %d transports", len(conns), len(transports))
	if ln != nil {
		_ = ln.Close()
	}
	if localLn != nil {
		_ = localLn.Close()
	}
	for _, c := range conns {
		c.close()
	}
	// A stream's close cancels that stream only, so the transports are closed
	// explicitly: otherwise a silent peer's connection would linger until the
	// idle timeout.
	for _, qconn := range transports {
		_ = qconn.CloseWithError(0, "")
	}
	for _, t := range tunnels {
		t.close()
	}
	s.previewProxies.Close()
}

// Addr reports the bound address, or nil before Start.
func (s *Server) Addr() net.Addr {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// Connected reports how many authenticated-or-handshaking connections are open.
func (s *Server) Connected() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns)
}

func (s *Server) ConnectionChanges() <-chan struct{} { return s.connChanges }

func (s *Server) signalConnectionChange() {
	select {
	case s.connChanges <- struct{}{}:
	default:
	}
}

// SetDevices replaces the paired device list and closes the connections of
// devices that are no longer paired. A removed phone must lose access at
// once, not at its next handshake.
func (s *Server) SetDevices(devices []Device) {
	if s == nil {
		return
	}
	next := append([]Device(nil), devices...)
	keep := make(map[string]bool, len(next))
	for _, d := range next {
		keep[d.ID] = true
	}
	s.mu.Lock()
	s.devices = next
	for id := range s.nonces {
		if !keep[id] {
			delete(s.nonces, id)
		}
	}
	for id := range s.tunnelTimes {
		if !keep[id] {
			delete(s.tunnelTimes, id)
		}
	}
	var dropped []*conn
	for c := range s.conns {
		if id := c.authenticatedDeviceID(); id != "" && !keep[id] {
			dropped = append(dropped, c)
		}
	}
	var droppedTunnels []*tunnelConn
	for t := range s.tunnels {
		if !keep[t.deviceID] {
			droppedTunnels = append(droppedTunnels, t)
			delete(s.tunnels, t)
		}
	}
	s.mu.Unlock()
	for _, c := range dropped {
		c.close()
	}
	for _, t := range droppedTunnels {
		t.close()
	}
	if len(next) == 0 {
		s.previewProxies.CloseAll()
	}
}

// SealFailures reports frames dropped because sealing returned nil. It is a
// last-line diagnostic: the app's byte budgets should keep it at zero.
func (s *Server) SealFailures() uint64 {
	if s == nil {
		return 0
	}
	return s.sealFailures.Load()
}

// SetRelay updates the relay endpoint reported in pairing links and in the
// hello event. Existing connections are untouched; only new handshakes and
// new links see the change.
func (s *Server) SetRelay(relayURL, room string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.cfg.RelayURL = relayURL
	s.cfg.Room = room
	s.mu.Unlock()
}

// relayEndpoint returns the current relay URL and room under the lock that
// guards SetRelay.
func (s *Server) relayEndpoint() (relayURL, room string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.RelayURL, s.cfg.Room
}

// Devices returns a copy of the paired device list.
func (s *Server) Devices() []Device {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Device, len(s.devices))
	for i, d := range s.devices {
		d.PSK = append([]byte(nil), d.PSK...)
		out[i] = d
	}
	return out
}

// PairingURI builds the jijm://pair URI for a known device.
func (s *Server) PairingURI(deviceID, deviceName string, hosts []string) (string, error) {
	if s == nil {
		return "", errors.New("remote: nil server")
	}
	s.mu.Lock()
	var device Device
	found := false
	for _, d := range s.devices {
		if d.ID == deviceID {
			device = d
			found = true
			break
		}
	}
	port := s.cfg.Port
	if port == 0 {
		port = DefaultPort
	}
	certPEM := s.cfg.CertPEM
	relayURL, room := s.cfg.RelayURL, s.cfg.Room
	workspaceID, hostID, hostKind := s.cfg.WorkspaceID, s.cfg.HostID, s.cfg.HostKind
	s.mu.Unlock()
	if !found {
		return "", fmt.Errorf("remote: unknown device %q", deviceID)
	}
	// The cached identity can be stale: a host that adopted a peer's
	// workspace after startup must still advertise the live id.
	if provider, ok := s.backend.(WorkspaceIdentityProvider); ok {
		if liveID, liveHost, liveKind := provider.WorkspaceIdentity(); liveID != "" {
			workspaceID, hostID, hostKind = liveID, liveHost, liveKind
		}
	}
	fingerprint, err := CertificateFingerprint(certPEM)
	if err != nil {
		return "", err
	}
	return PairingURI(Pairing{
		Version:         ProtocolVersion,
		DeviceID:        deviceID,
		DeviceName:      deviceName,
		HostName:        core.LocalHostname(),
		CertFingerprint: fingerprint,
		PSK:             device.PSK,
		Port:            port,
		Hosts:           hosts,
		Relay:           relayURL,
		Room:            room,
		WorkspaceID:     workspaceID,
		HostID:          hostID,
		HostKind:        hostKind,
	})
}

// Publish pushes changed state to every connection. Call it on the UI thread
// at most 10 times per second.
func (s *Server) Publish() {
	s.FlushPublish(s.CollectPublish())
}

// PublishBatch is one publish tick's backend reads. CollectPublish takes them
// on the UI thread; FlushPublish encodes, seals and queues them, so the
// expensive half can run on a background goroutine.
type PublishBatch struct {
	now      time.Time
	snapshot Snapshot
	targets  []publishTarget
}

type chatSubscription struct {
	id         string
	version    uint64
	generation uint64
}

type publishTarget struct {
	conn          *conn
	resync        bool
	watch         chatSubscription
	settings      *ChatSettings
	commands      *ChatCommandsResult
	btw           *ChatBtwState
	agentStatus   *ChatAgentStatus
	chat          *ChatSnapshot
	resolveImages func([]ChatItem)
	terminal      *terminalPublish
	shell         *shellPublish
	frames        []framePublish
}

type terminalPublish struct {
	runID  string
	text   TerminalText
	resync bool
}

type shellPublish struct {
	shell    ShellTextResult
	resync   bool
	attached bool
}

type terminalAttachment struct {
	runID       string
	lastFrameAt time.Time
}

type framePublish struct {
	attachment *terminalAttachment
	frame      ShellFrame
}

func (s *Server) NotifiesDeviceSeen() bool { return s.cfg.OnDeviceSeen != nil }

func (s *Server) CollectPublish() *PublishBatch {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed || s.backend == nil || len(s.conns) == 0 {
		s.mu.Unlock()
		return nil
	}
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	backend := s.backend
	s.mu.Unlock()

	// A connection inserted before its handshake has no codec yet. Skipping
	// it leaves its resync flag set, so the first tick after readiness still
	// delivers the full lists; computing and caching them here would consume
	// the only resend it will ever ask for.
	ready := conns[:0]
	for _, c := range conns {
		if c.ready() {
			ready = append(ready, c)
		}
	}
	conns = ready
	if len(conns) == 0 {
		return nil
	}

	batch := &PublishBatch{now: time.Now(), snapshot: backend.Snapshot()}
	commandsBackend, _ := backend.(interface {
		ChatCommandsSnapshot(string) (ChatCommandsResult, error)
	})
	btwBackend, _ := backend.(interface {
		ChatBtwSnapshot(string) (ChatBtwState, error)
	})
	agentStatusBackend, _ := backend.(interface {
		ChatAgentStatusSnapshot(string) (ChatAgentStatus, error)
	})
	frames, _ := backend.(publishFrames)
	if frames == nil {
		frames, _ = TerminalSessions(backend)
	}
	batch.targets = make([]publishTarget, 0, len(conns))
	for _, c := range conns {
		t := publishTarget{conn: c, resync: c.takeResync(), watch: c.chatState()}
		if chatID := t.watch.id; chatID != "" {
			if settings, err := backend.ChatSettings(chatID); err == nil {
				t.settings = &settings
			}
			if commandsBackend != nil {
				if commands, err := commandsBackend.ChatCommandsSnapshot(chatID); err == nil {
					t.commands = &commands
				}
			}
			if btwBackend != nil {
				if btw, err := btwBackend.ChatBtwSnapshot(chatID); err == nil {
					t.btw = &btw
				}
			}
			if agentStatusBackend != nil {
				if st, err := agentStatusBackend.ChatAgentStatusSnapshot(chatID); err == nil {
					t.agentStatus = &st
				}
			}
			if t.resync || !chatVersionUnchanged(backend, chatID, t.watch.version) {
				if chat, resolveImages, err := captureChat(backend, chatID); err == nil && (t.resync || chat.Version != t.watch.version) {
					t.chat = &chat
					t.resolveImages = resolveImages
				}
			}
		}
		t.terminal = c.collectTerminal(backend, batch.now, t.resync)
		t.shell = c.collectShell(backend, batch.now, t.resync)
		if frames != nil {
			t.frames = c.collectTerminalFrames(frames, batch.now)
		}
		batch.targets = append(batch.targets, t)
	}
	return batch
}

// FlushPublish encodes and sends one collected batch. It is safe to call off
// the UI thread and must be serialized with any other flush.
func (s *Server) FlushPublish(batch *PublishBatch) {
	if s == nil || batch == nil {
		return
	}
	snapshot := batch.snapshot
	chatsFrame, chatsChanged := s.listFrame(&s.lastChats, "chats", chatsEvent{
		Version: snapshot.Version, Chats: nonNilChats(snapshot.Chats),
	})
	runsFrame, runsChanged := s.listFrame(&s.lastRuns, "runs", runsEvent{
		Version: snapshot.Version, Runs: nonNilRuns(snapshot.Runs),
	})
	projectsFrame, projectsChanged := s.listFrame(&s.lastProjects, "projects", projectsEvent{
		Version: snapshot.Version, Projects: nonNilProjects(snapshot.Projects),
	})
	for _, t := range batch.targets {
		c := t.conn
		if t.resync || chatsChanged {
			c.pushRaw(chatsFrame)
		}
		if t.resync || runsChanged {
			c.pushRaw(runsFrame)
		}
		if t.resync || projectsChanged {
			c.pushRaw(projectsFrame)
		}
		s.flushChat(t)
		c.flushTerminal(t.terminal, batch.now)
		c.flushShell(t.shell, batch.now)
		for _, frame := range t.frames {
			c.flushTerminalFrame(frame)
		}
	}
}

func (s *Server) flushChat(t publishTarget) {
	if t.watch.id == "" {
		return
	}
	c := t.conn
	chatID := t.watch.id
	var chat ChatSnapshot
	if t.chat != nil {
		chat = completeChatSnapshot(chatID, *t.chat, t.resolveImages)
	}
	c.chatSendMu.Lock()
	defer c.chatSendMu.Unlock()
	if c.chatState() != t.watch {
		return
	}
	if t.settings != nil {
		c.pushSettings(chatID, *t.settings, t.resync)
	}
	if t.commands != nil {
		c.pushChatCommands(chatID, *t.commands, t.resync)
	}
	if t.btw != nil {
		c.pushChatBtw(chatID, *t.btw, t.resync)
	}
	if t.agentStatus != nil {
		c.pushChatAgentStatus(chatID, *t.agentStatus, t.resync)
	}
	if t.chat != nil {
		s.pushChatUpdate(c, chatID, chat)
		c.mu.Lock()
		c.chatWatch.version = chat.Version
		c.mu.Unlock()
	}
}

func (c *conn) collectTerminal(backend PublishSource, now time.Time, resync bool) *terminalPublish {
	c.mu.Lock()
	runID := c.runID
	due := resync || now.Sub(c.lastTerminalAt) >= terminalPushInterval
	c.mu.Unlock()
	if runID == "" || !due {
		return nil
	}
	backend.RequestTerminal(runID)
	text, _ := backend.Terminal(runID)
	return &terminalPublish{runID: runID, text: text, resync: resync}
}

func (c *conn) flushTerminal(p *terminalPublish, now time.Time) {
	if p == nil {
		return
	}
	c.mu.Lock()
	c.lastTerminalAt = now
	changed := p.text.Text != c.lastTerminalText
	if changed {
		c.lastTerminalText = p.text.Text
	}
	c.mu.Unlock()
	if changed || p.resync {
		c.pushEvent("terminal", terminalEvent{RunID: p.runID, TerminalText: p.text})
	}
}

func (c *conn) collectShell(backend PublishSource, now time.Time, resync bool) *shellPublish {
	c.mu.Lock()
	watched := c.shellWatched
	_, attached := c.termAttached[shellRunID]
	due := resync || now.Sub(c.lastShellAt) >= shellPushInterval
	c.mu.Unlock()
	if !watched || !due {
		return nil
	}
	var shell ShellTextResult
	if attached {
		shell.ShellStatusResult = backend.ShellState()
		shell.AtMS = now.UnixMilli()
	} else {
		shell = backend.ShellText()
	}
	return &shellPublish{shell: shell, resync: resync, attached: attached}
}

func (c *conn) flushShell(p *shellPublish, now time.Time) {
	if p == nil {
		return
	}
	sig := shellStatusSig(p.shell.ShellStatusResult)
	c.mu.Lock()
	changed := sig != c.lastShellSig
	if !p.attached {
		changed = changed || p.shell.Text != c.lastShellText
	}
	c.lastShellAt = now
	if changed {
		c.lastShellText = p.shell.Text
		c.lastShellSig = sig
	}
	c.mu.Unlock()
	if changed || p.resync {
		c.pushEvent("shell", p.shell)
	}
}

func (c *conn) collectTerminalFrames(sessions publishFrames, now time.Time) []framePublish {
	due := c.dueTerminalAttachments(now)
	if len(due) == 0 {
		return nil
	}
	frames := make([]framePublish, 0, len(due))
	for _, attachment := range due {
		frame, ok := sessions.Frame(c.id, attachment.runID)
		if ok {
			frames = append(frames, framePublish{attachment: attachment, frame: frame})
		}
	}
	return frames
}

func (c *conn) flushTerminalFrame(frame framePublish) {
	c.mu.Lock()
	defer c.mu.Unlock()
	runID := frame.attachment.runID
	if c.termAttached[runID] == frame.attachment {
		c.pushTerminalFrame(runID, frame.frame)
	}
}

func chatVersionUnchanged(backend PublishSource, chatID string, version uint64) bool {
	vb, ok := backend.(ChatVersionBackend)
	return ok && vb.ChatVersion(chatID) == version
}

// PushBlobWanted tells the device that wrote a waiting item which attachment
// ids the host still needs (spec 9). The device is matched by its pairing id
// or by the document device id it announced in sync.hello; an empty deviceID
// broadcasts to every connected client. The event is additive: a client that
// does not know it ignores it.
func (s *Server) PushBlobWanted(deviceID string, ids []string) {
	if s == nil || len(ids) == 0 {
		return
	}
	event := blobWantedEvent{IDs: append([]string(nil), ids...)}
	s.mu.Lock()
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		if deviceID != "" && !c.wantsBlobEvent(deviceID) {
			continue
		}
		c.pushEvent("blob.wanted", event)
	}
}

// wantsBlobEvent reports whether this connection speaks for deviceID. A phone
// announces its document device id in sync.hello; that id, not the pairing id,
// is the author written onto its items.
func (c *conn) wantsBlobEvent(deviceID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deviceID == deviceID || c.docDeviceID == deviceID
}

// authenticatedDeviceID returns the pairing device id the handshake assigned,
// or "" while the connection is unauthenticated. Every read goes through this
// accessor so it races safely with SetDevices.
func (c *conn) authenticatedDeviceID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deviceID
}

// authenticateConn assigns the handshake identity under the locks SetDevices
// uses, so a sweep either sees the connection before assignment or the
// handshake sees the revocation. It reports false (and closes the connection)
// when the device was revoked while the handshake ran.
func (s *Server) authenticateConn(c *conn, device Device, name string) bool {
	s.mu.Lock()
	paired := false
	for _, d := range s.devices {
		if d.ID == device.ID {
			paired = true
			break
		}
	}
	if paired {
		c.mu.Lock()
		c.deviceID = device.ID
		c.deviceName = name
		c.mu.Unlock()
	}
	s.mu.Unlock()
	if !paired {
		c.close()
	}
	return paired
}

// Notice broadcasts a one-line notice to connected clients.
func (s *Server) Notice(text string, isError bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		c.pushEvent("notice", noticeEvent{Text: text, IsError: isError})
	}
}

// maxEventBodyBytes leaves room in one frame for the event envelope, the
// AEAD tag and the frame header before Seal's 1 MiB cap.
const maxEventBodyBytes = MaxFrameSize - (64 << 10)

func (s *Server) listFrame(cache *listCache, name string, data any) ([]byte, bool) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, false
	}
	if len(raw) > maxEventBodyBytes {
		data = trimListData(data, maxEventBodyBytes)
		if raw, err = json.Marshal(data); err != nil {
			return nil, false
		}
	}
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	if cache.frame != nil && bytes.Equal(raw, cache.body) {
		return cache.frame, false
	}
	frame, err := json.Marshal(event{Event: name, Data: json.RawMessage(raw)})
	if err != nil {
		return nil, false
	}
	cache.body = raw
	cache.frame = frame
	return frame, true
}

// trimListData drops the oldest entries of an oversize list event until its
// body fits budget. Lists keep their newest entries; order is preserved.
func trimListData(data any, budget int) any {
	switch ev := data.(type) {
	case chatsEvent:
		ev.Chats = nonNilChats(trimOldest(ev.Chats, budget))
		return ev
	case runsEvent:
		ev.Runs = nonNilRuns(trimOldest(ev.Runs, budget))
		return ev
	case projectsEvent:
		ev.Projects = nonNilProjects(trimOldest(ev.Projects, budget))
		return ev
	}
	return data
}

func completeChatSnapshot(chatID string, chat ChatSnapshot, resolveImages func([]ChatItem)) ChatSnapshot {
	if resolveImages != nil {
		chat.Items = slices.Clone(chat.Items)
		resolveImages(chat.Items)
	}
	envelope, _ := json.Marshal(chatEvent{ChatID: chatID, Version: chat.Version, Items: []ChatItem{}, Truncated: true})
	items := trimOldest(chat.Items, maxEventBodyBytes-len(envelope)-1)
	chat.Truncated = chat.Truncated || len(items) < len(chat.Items)
	chat.Items = items
	return chat
}

func trimOldest[T any](items []T, budget int) []T {
	total := 0
	start := len(items)
	for i := len(items) - 1; i >= 0; i-- {
		raw, err := json.Marshal(items[i])
		if err != nil {
			break
		}
		size := len(raw) + 1
		if total+size > budget {
			break
		}
		total += size
		start = i
	}
	return items[start:]
}

func (s *Server) acceptLoop(ln *quic.Listener) {
	for {
		qconn, err := ln.Accept(context.Background())
		if err != nil {
			return
		}
		go s.serveQUICConn(qconn)
	}
}

// serveQUICConn admits one QUIC connection and serves every stream it carries.
// Each stream is its own connection: its own PSK handshake, frame codec, send
// queue and admission slot, exactly as when every stream arrived on a
// connection of its own. The first stream's connection is registered before
// AcceptStream, so a peer that never opens one still occupies a slot until the
// pre-auth deadline closes it.
//
// The QUIC connection outlives any single stream: a stream that ends cancels
// only itself, and the connection closes when the transport ends.
func (s *Server) serveQUICConn(qconn *quic.Conn) {
	ip := connIPPString(qconn)
	// Until the first stream arrives, this record is the connection's only
	// claim on a slot, so closing it must close the transport. Once a stream
	// owns the record, closing it cancels that stream only — otherwise revoking
	// one device would also cut every other stream on the connection.
	var firstStream atomic.Pointer[quic.Stream]
	first := s.newConn(nil, ip, func() {
		if stream := firstStream.Load(); stream != nil {
			cancelQUICStream(stream)
			return
		}
		_ = qconn.CloseWithError(0, "")
	}, false)
	s.trackQUICConn(qconn)
	defer s.untrackQUICConn(qconn)

	deadline := time.Now().Add(handshakeTimeout)
	ctx, cancel := context.WithDeadline(qconn.Context(), deadline)
	stream, err := qconn.AcceptStream(ctx)
	cancel()
	if err != nil {
		s.logf("conn %s ip=%s: accept stream: %v", first.id, ip, err)
		first.close()
		return
	}
	firstStream.Store(stream)
	first.stream = stream

	hello, ok := s.readHello(first, deadline)
	switch {
	case ok && hello.Tunnel != nil:
		if _, auth := s.tunnelHelloAuth(hello); !auth {
			s.allowHandshake(ip, time.Now())
			first.close()
		} else {
			go s.serveTunnelStream(first, hello, deadline)
		}
	default:
		if !s.admit(ip) {
			_ = qconn.CloseWithError(0, "rejected")
			return
		}
		if !s.registerConn(first) {
			first.close()
			return
		}
		go func() {
			defer s.finishConn(first)
			if ok {
				s.serveHello(first, hello, deadline)
			}
		}()
	}

	for {
		stream, err := qconn.AcceptStream(qconn.Context())
		if err != nil {
			return
		}
		extra := stream
		c := s.newConn(extra, ip, func() { cancelQUICStream(extra) }, false)
		go s.serveExtraStream(c)
	}
}

func (s *Server) serveExtraStream(c *conn) {
	deadline := time.Now().Add(handshakeTimeout)
	hello, ok := s.readHello(c, deadline)
	if ok && hello.Tunnel != nil {
		if _, auth := s.tunnelHelloAuth(hello); !auth {
			s.allowHandshake(c.remoteAddr, time.Now())
			c.close()
			return
		}
		s.serveTunnelStream(c, hello, deadline)
		return
	}
	if !s.admit(c.remoteAddr) {
		s.logf("conn ip=%s: extra stream refused", c.remoteAddr)
		c.close()
		return
	}
	if !s.registerConn(c) {
		c.close()
		return
	}
	defer s.finishConn(c)
	if ok {
		s.serveHello(c, hello, deadline)
	}
}

// cancelQUICStream ends one logical connection on a shared QUIC connection.
// Both directions are cancelled so the peer's read loop stops now instead of
// waiting for a final size, while the connection itself stays up.
func cancelQUICStream(stream *quic.Stream) {
	stream.CancelRead(streamCancelCode)
	stream.CancelWrite(streamCancelCode)
}

// QUICConnections reports how many QUIC connections are live. It is the
// diagnostic that distinguishes one shared connection (both streams of a paired
// desktop) from one connection per logical connection, as an older host gives.
func (s *Server) QUICConnections() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.quicConns)
}

// trackQUICConn remembers a live QUIC connection so Stop can tear it down.
// Streams own their own close, so without this the transport of a connection
// whose peer is silent would linger until the idle timeout.
func (s *Server) trackQUICConn(qconn *quic.Conn) {
	s.mu.Lock()
	if s.quicConns == nil {
		s.quicConns = make(map[*quic.Conn]struct{})
	}
	s.quicConns[qconn] = struct{}{}
	s.mu.Unlock()
}

func (s *Server) untrackQUICConn(qconn *quic.Conn) {
	s.mu.Lock()
	delete(s.quicConns, qconn)
	s.mu.Unlock()
}

func (s *Server) admit(remoteAddr string) bool {
	s.mu.Lock()
	closed := s.closed
	count := len(s.conns)
	s.mu.Unlock()
	if closed {
		s.logf("admit rejected: server closed ip=%s", remoteAddr)
		return false
	}
	if count >= maxConnections {
		s.logf("admit rejected: connection cap ip=%s conns=%d max=%d", remoteAddr, count, maxConnections)
		return false
	}
	if !s.allowHandshake(remoteAddr, time.Now()) {
		return false
	}
	s.logf("admitted ip=%s conns=%d", remoteAddr, count)
	return true
}

func connIPPString(qconn *quic.Conn) string {
	addr := qconn.RemoteAddr()
	if udp, ok := addr.(*net.UDPAddr); ok {
		return udp.IP.String()
	}
	return addr.String()
}

func (s *Server) allowHandshake(ip string, now time.Time) bool {
	s.mu.Lock()
	cutoff := now.Add(-handshakeWindow)
	times := s.handshakeTimes[ip]
	kept := times[:0]
	for _, t := range times {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= maxHandshakeAttempts {
		s.handshakeTimes[ip] = kept
		attempts := len(kept)
		s.mu.Unlock()
		s.logf("admit rejected: rate limit ip=%s attempts=%d window=%s", ip, attempts, handshakeWindow)
		return false
	}
	s.handshakeTimes[ip] = append(kept, now)
	s.mu.Unlock()
	return true
}

// nonceRecord is one accepted c_nonce and when it was seen.
type nonceRecord struct {
	nonce string
	at    time.Time
}

// acceptNonce records a device's c_nonce and reports whether it is fresh.
// A replay of a nonce seen within nonceReplayTTL is refused; the cache keeps
// only the newest nonceReplayLimit nonces per device. It is the actual
// defence against a relay replaying a captured hello (spec §12.3).
func (s *Server) acceptNonce(deviceID, nonce string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := now.Add(-nonceReplayTTL)
	records := s.nonces[deviceID]
	kept := records[:0]
	for _, rec := range records {
		if rec.at.After(cutoff) {
			kept = append(kept, rec)
		}
	}
	for _, rec := range kept {
		if rec.nonce == nonce {
			s.nonces[deviceID] = kept
			return false
		}
	}
	kept = append(kept, nonceRecord{nonce: nonce, at: now})
	if len(kept) > nonceReplayLimit {
		kept = kept[len(kept)-nonceReplayLimit:]
	}
	s.nonces[deviceID] = kept
	return true
}

// device resolves a hello's device id. When ok is false, reason names which
// condition rejected it: an unknown id or an expired pending pairing.
func (s *Server) device(id string) (Device, bool, string) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.devices {
		if d.ID != id {
			continue
		}
		// A pairing QR that never completed a handshake is temporary. Once
		// the phone has connected, LastSeen is non-zero and the device stays
		// valid across restarts.
		if d.LastSeen == 0 && d.PairedAt > 0 &&
			now.Sub(time.UnixMilli(d.PairedAt)) > PendingPairingTTL {
			return Device{}, false, "expired pending pairing"
		}
		return d, true, ""
	}
	return Device{}, false, "unknown device id"
}

func (s *Server) touchDevice(id string) {
	s.mu.Lock()
	for i := range s.devices {
		if s.devices[i].ID == id {
			s.devices[i].LastSeen = time.Now().UnixMilli()
			break
		}
	}
	s.mu.Unlock()
	if s.cfg.OnDeviceSeen != nil {
		s.cfg.OnDeviceSeen()
	}
	if s.cfg.OnPublishInterest != nil {
		s.cfg.OnPublishInterest()
	}
}

func (s *Server) removeConn(c *conn) {
	s.mu.Lock()
	_, wasRegistered := s.conns[c]
	delete(s.conns, c)
	if wasRegistered && len(s.conns) == 0 {
		s.signalConnectionChange()
	}
	s.mu.Unlock()
	if wasRegistered && s.cfg.OnPublishInterest != nil {
		s.cfg.OnPublishInterest()
	}
}

// streamConn is the byte stream serveConn needs, independent of QUIC. The
// QUIC stream and a relay virtual stream both satisfy it.
type streamConn interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
}

// StreamConn names the byte stream ServeStream accepts, so packages outside
// remote (the app and its test seams) can pass the method along.
type StreamConn = streamConn

// conn is one authenticated connection over either transport.
type conn struct {
	srv        *Server
	id         string
	stream     streamConn
	remoteAddr string
	closeFn    func()
	// Cast streams have their own writer and do not receive workspace pushes.
	castOnly        atomic.Bool
	castSourceQuery atomic.Bool
	relayed         bool // arrived over the WSS relay
	// local marks a same-user Unix socket connection. It skips the PSK
	// handshake and uses a plain frame codec.
	local bool
	// peerUID is the local socket's verified peer uid, zero for network
	// connections.
	peerUID uint32
	codec   frameCoder

	deviceID   string
	deviceName string

	// sendMu covers the codec and the seal+enqueue pair. Publish runs on the
	// UI thread while handleRequest runs on the socket goroutine; without
	// one lock around both, two Seal calls can take nonces in one order and
	// reach the queue in the other.
	sendMu sync.Mutex

	queue         chan []byte
	done          chan struct{}
	closeOnce     sync.Once
	closeDisarmed atomic.Bool

	chatSendMu sync.Mutex
	mu         sync.Mutex
	chatWatch  chatSubscription
	// gitWatch is this connection's optional host-side repository watcher.
	// A new git.watch replaces it; closing the connection stops it.
	gitWatchMu     sync.Mutex
	gitWatchSeq    uint64
	gitWatchCancel context.CancelFunc
	gitWatchStop   func()
	settingsSig    string
	// commandsSig is the encoded slash-command projection this connection
	// last received for the watched chat, so Publish pushes only a change.
	commandsSig      string
	btwSig           string
	agentStatusSig   string
	runID            string
	resync           bool
	lastTerminalAt   time.Time
	lastTerminalText string

	// shellWatched mirrors the personal shell rather than a run terminal.
	// lastShellSig covers the status fields and lastShellText the screen, so
	// Publish can push only a real change.
	shellWatched  bool
	lastShellAt   time.Time
	lastShellSig  string
	lastShellText string

	termAttached map[string]*terminalAttachment

	// blobTransfers holds this connection's in-progress blob.put uploads,
	// keyed by transfer_id. Only the connection's read loop touches the map;
	// closing the connection discards unfinished transfers (spec 8.3: a
	// reconnect restarts the blob rather than resuming half a chunk).
	blobTransfers map[string]*blobTransfer
	// syncPending is the undrained tail of a paged sync reply, oldest first.
	// Guarded by mu; only the connection's read loop appends or drains it.
	syncPending []queuedSyncMessage
	// docDeviceID is the device id this client announced in sync.hello. It
	// names the author of document rows the client writes and can differ
	// from the pairing device id; blob.wanted targets it. Guarded by mu.
	docDeviceID string
}

// blobTransfer is one blob.put upload being assembled from its chunks.
type blobTransfer struct {
	id       string
	chunks   map[uint64][]byte
	size     int64
	final    uint64
	hasFinal bool
}

// maxBlobTransfers bounds one connection's simultaneous uploads. A phone
// sends one blob at a time, so a handful leaves room for retries while a
// hostile client cannot multiply the 32 MiB assembly budget.
const maxBlobTransfers = 4

// maxBlobChunksPerTransfer bounds one upload's chunk-map entries. The byte
// cap alone does not: a client can send millions of tiny chunks before the
// assembled size approaches MaxBlobBytes. A full 32 MiB blob at the 512 KiB
// chunk ceiling is 64 chunks; the slack covers smaller chunks and retries.
const maxBlobChunksPerTransfer = MaxBlobBytes/MaxBlobPutChunkBytes + 16

// maxBlobChunksPerConn bounds the entries across one connection's transfers,
// so four uploads cannot multiply the per-transfer map overhead.
const maxBlobChunksPerConn = maxBlobTransfers * maxBlobChunksPerTransfer

// ServeStream runs the paired handshake and frame loop over an arbitrary byte
// stream. The relay client calls it once per virtual stream; QUIC connections
// reach the same path through serveQUICConn. closeFn tears the underlying
// transport down when the connection ends; it may be nil.
func (s *Server) ServeStream(stream streamConn, remoteAddr string, closeFn func()) {
	if stream == nil {
		return
	}
	if remoteAddr == "" {
		remoteAddr = "relay"
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		if closeFn != nil {
			closeFn()
		}
		return
	}
	c := s.newConn(stream, remoteAddr, closeFn, true)
	deadline := time.Now().Add(handshakeTimeout)
	hello, ok := s.readHello(c, deadline)
	if ok && hello.Tunnel != nil {
		_ = writeTunnelAck(stream, deadline, tunnelAck{T: "tunnel", Error: "tunnel requires a direct connection"})
		c.close()
		return
	}
	if !s.admit(remoteAddr) {
		c.close()
		return
	}
	if !s.registerConn(c) {
		c.close()
		return
	}
	defer s.finishConn(c)
	if ok {
		s.serveHello(c, hello, deadline)
	}
}

// newConn builds the per-connection state shared by both transports.
func (s *Server) newConn(stream streamConn, remoteAddr string, closeFn func(), relayed bool) *conn {
	return &conn{
		srv:           s,
		id:            fmt.Sprintf("c%d", s.connSeq.Add(1)),
		stream:        stream,
		remoteAddr:    remoteAddr,
		closeFn:       closeFn,
		relayed:       relayed,
		queue:         make(chan []byte, sendQueueSize),
		done:          make(chan struct{}),
		resync:        true,
		blobTransfers: make(map[string]*blobTransfer),
		termAttached:  make(map[string]*terminalAttachment),
	}
}

// registerConn inserts a connection into the live set. It reports false when
// the server is already closed, in which case the caller closes the stream.
func (s *Server) registerConn(c *conn) bool {
	s.logf("conn %s ip=%s: opened", c.id, c.remoteAddr)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.logf("conn %s ip=%s: rejected, server closed", c.id, c.remoteAddr)
		return false
	}
	s.conns[c] = struct{}{}
	count := len(s.conns)
	if count == 1 {
		s.signalConnectionChange()
	}
	s.mu.Unlock()
	s.logf("conn %s ip=%s: registered conns=%d", c.id, c.remoteAddr, count)
	return true
}

// finishConn removes a connection and tears its transport down.
func (s *Server) finishConn(c *conn) {
	s.removeConn(c)
	c.close()
	if sessions, ok := TerminalSessions(s.backend); ok {
		s.releaseTerminalAttach(c, sessions)
	}
}

type tunnelConn struct {
	conn     *conn
	deviceID string
	target   net.Conn
}

func (t *tunnelConn) close() {
	if t.target != nil {
		_ = t.target.Close()
	}
	if t.conn != nil {
		t.conn.close()
	}
}

func (s *Server) registerTunnel(t *tunnelConn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if s.tunnels == nil {
		s.tunnels = make(map[*tunnelConn]struct{})
	}
	limit := s.tunnelStreamLimit
	if limit <= 0 {
		limit = maxTunnelStreams
	}
	if len(s.tunnels) >= limit {
		return false
	}
	s.tunnels[t] = struct{}{}
	return true
}

func (s *Server) unregisterTunnel(t *tunnelConn) {
	s.mu.Lock()
	delete(s.tunnels, t)
	s.mu.Unlock()
}

func (s *Server) tunnelHelloAuth(hello helloMessage) (Device, bool) {
	if hello.Tunnel == nil {
		return Device{}, false
	}
	device, ok, _ := s.device(hello.DeviceID)
	if !ok {
		return Device{}, false
	}
	nonce, err := base64.RawURLEncoding.DecodeString(hello.CNonce)
	if err != nil || len(nonce) != 32 {
		return Device{}, false
	}
	proof, err := base64.RawURLEncoding.DecodeString(hello.Proof)
	if err != nil || len(proof) != 32 {
		return Device{}, false
	}
	if !hmac.Equal(proof, TunnelProof(device.PSK, hello.V, hello.DeviceID, hello.CNonce, hello.Tunnel.Host, hello.Tunnel.Port)) {
		return Device{}, false
	}
	return device, true
}

func (s *Server) allowTunnelHandshake(deviceID string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := s.tunnelHandshakeLimit
	if limit <= 0 {
		limit = maxTunnelHandshakes
	}
	if s.tunnelTimes == nil {
		s.tunnelTimes = make(map[string][]time.Time)
	}
	cutoff := now.Add(-handshakeWindow)
	times := s.tunnelTimes[deviceID]
	kept := times[:0]
	for _, t := range times {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limit {
		s.tunnelTimes[deviceID] = kept
		return false
	}
	s.tunnelTimes[deviceID] = append(kept, now)
	return true
}

func (s *Server) serveTunnelStream(c *conn, hello helloMessage, deadline time.Time) {
	id, remoteAddr := c.id, c.remoteAddr
	stream := c.stream
	defer func() {
		_ = stream.Close()
		c.closeDisarmed.Store(true)
		c.close()
	}()
	device, ok := s.tunnelHelloAuth(hello)
	if !ok {
		s.logf("conn %s ip=%s: tunnel hello refused device=%q", id, remoteAddr, hello.DeviceID)
		return
	}
	if !s.acceptNonce(device.ID, hello.CNonce, time.Now()) {
		s.logf("conn %s ip=%s: replayed tunnel nonce device=%q", id, remoteAddr, hello.DeviceID)
		return
	}
	if !s.allowTunnelHandshake(device.ID, time.Now()) {
		s.logf("conn %s ip=%s: tunnel handshake budget spent device=%q", id, remoteAddr, hello.DeviceID)
		_ = writeTunnelAck(stream, deadline, tunnelAck{T: "tunnel", Error: "too many tunnel handshakes"})
		return
	}

	target, ok := normalizeTunnelTarget(hello.Tunnel.Host)
	if !ok || !validTunnelPort(hello.Tunnel.Port) {
		s.logf("conn %s ip=%s: tunnel target refused host=%q port=%d", id, remoteAddr, hello.Tunnel.Host, hello.Tunnel.Port)
		_ = writeTunnelAck(stream, deadline, tunnelAck{T: "tunnel", Error: "target must be a loopback address on port 1024-65535"})
		return
	}
	addr := net.JoinHostPort(target, strconv.Itoa(hello.Tunnel.Port))
	ctx, cancel := context.WithTimeout(context.Background(), tunnelDialTimeout)
	defer cancel()
	upstream, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		s.logf("conn %s ip=%s: tunnel dial %s: %v", id, remoteAddr, addr, err)
		_ = writeTunnelAck(stream, deadline, tunnelAck{T: "tunnel", Error: err.Error()})
		return
	}
	tunnel := &tunnelConn{conn: c, deviceID: device.ID, target: upstream}
	if !s.registerTunnel(tunnel) {
		_ = upstream.Close()
		_ = writeTunnelAck(stream, deadline, tunnelAck{T: "tunnel", Error: "too many open tunnels"})
		return
	}
	defer s.unregisterTunnel(tunnel)
	defer upstream.Close()

	if err := writeTunnelAck(stream, deadline, tunnelAck{T: "tunnel", OK: true}); err != nil {
		s.logf("conn %s ip=%s: tunnel ack: %v", id, remoteAddr, err)
		return
	}
	s.logf("conn %s ip=%s: tunnel open device=%q target=%s", id, remoteAddr, device.ID, addr)

	go func() {
		_, _ = io.Copy(upstream, stream)
		if cw, ok := upstream.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
	}()
	_, _ = io.Copy(stream, upstream)
}

func writeTunnelAck(stream streamConn, deadline time.Time, ack tunnelAck) error {
	raw, err := json.Marshal(ack)
	if err != nil {
		return err
	}
	_ = stream.SetWriteDeadline(deadline)
	_, err = stream.Write(append(raw, '\n'))
	_ = stream.SetWriteDeadline(time.Time{})
	return err
}

func (s *Server) serveStream(c *conn, deadline time.Time) {
	hello, ok := s.readHello(c, deadline)
	if !ok {
		return
	}
	s.serveHello(c, hello, deadline)
}

func (s *Server) readHello(c *conn, deadline time.Time) (helloMessage, bool) {
	stream := c.stream
	_ = stream.SetReadDeadline(deadline)
	line, err := readHandshakeLine(stream, maxHandshakeLine)
	_ = stream.SetReadDeadline(time.Time{})
	if err != nil {
		s.logf("conn %s ip=%s: read hello: %v", c.id, c.remoteAddr, err)
		return helloMessage{}, false
	}
	var hello helloMessage
	if err := json.Unmarshal(line, &hello); err != nil {
		s.logf("conn %s ip=%s: decode hello: %v", c.id, c.remoteAddr, err)
		return helloMessage{}, false
	}
	return hello, true
}

func (s *Server) serveHello(c *conn, hello helloMessage, deadline time.Time) {
	id, remoteAddr := c.id, c.remoteAddr
	stream := c.stream
	if hello.T != "hello" || hello.V != ProtocolVersion {
		s.logf("conn %s ip=%s: unsupported hello type=%q version=%d", id, remoteAddr, hello.T, hello.V)
		return
	}
	// A local hello has no PSK proof. Only the Unix acceptor, which checked
	// the peer uid, may serve one.
	if hello.Local {
		s.logf("conn %s ip=%s: local hello on a paired transport", id, remoteAddr)
		return
	}
	if hello.Tunnel != nil {
		s.removeConn(c)
		s.serveTunnelStream(c, hello, deadline)
		return
	}
	// The session handshake derives per-connection keys, so a peer that does
	// not announce X25519 support is refused here, before any PSK proof is
	// checked. Sending the refusal in a welcome line makes the reason visible
	// to a v2 client instead of an unexplained close; older clients reject
	// the missing nonce exactly as they reject any malformed welcome.
	if hello.HV != HandshakeVersion {
		s.logf("conn %s ip=%s: unsupported handshake version %d device=%q", id, remoteAddr, hello.HV, hello.DeviceID)
		refusal, err := json.Marshal(welcomeMessage{
			T: "welcome", V: ProtocolVersion, HV: HandshakeVersion,
			Error: "unsupported handshake version",
		})
		if err == nil {
			_ = stream.SetWriteDeadline(deadline)
			_, _ = stream.Write(append(refusal, '\n'))
			_ = stream.SetWriteDeadline(time.Time{})
		}
		return
	}
	device, ok, reason := s.device(hello.DeviceID)
	if !ok {
		s.logf("conn %s ip=%s: device %q rejected: %s", id, remoteAddr, hello.DeviceID, reason)
		return
	}
	nonce, err := base64.RawURLEncoding.DecodeString(hello.CNonce)
	if err != nil || len(nonce) != 32 {
		s.logf("conn %s ip=%s: bad nonce device=%q size=%d err=%v", id, remoteAddr, hello.DeviceID, len(nonce), err)
		return
	}
	proof, err := base64.RawURLEncoding.DecodeString(hello.Proof)
	if err != nil || len(proof) != 32 {
		s.logf("conn %s ip=%s: bad proof device=%q size=%d err=%v", id, remoteAddr, hello.DeviceID, len(proof), err)
		return
	}
	if !hmac.Equal(proof, HelloProof(device.PSK, HandshakeVersion, hello.DeviceID, hello.CNonce, hello.Eph)) {
		s.logf("conn %s ip=%s: proof mismatch device=%q", id, remoteAddr, hello.DeviceID)
		return
	}
	// The proof is verified before the cache is touched, so an
	// unauthenticated peer can neither fill it nor poison a later hello.
	if !s.acceptNonce(device.ID, hello.CNonce, time.Now()) {
		s.logf("conn %s ip=%s: replayed hello nonce device=%q", id, remoteAddr, hello.DeviceID)
		return
	}
	clientPub, err := ParseEphemeralPublic(hello.Eph)
	if err != nil {
		s.logf("conn %s ip=%s: bad ephemeral key device=%q: %v", id, remoteAddr, hello.DeviceID, err)
		return
	}

	sNonce, err := randomToken(32)
	if err != nil {
		s.logf("conn %s ip=%s: server nonce: %v", id, remoteAddr, err)
		return
	}
	serverKey, err := NewEphemeralKey()
	if err != nil {
		s.logf("conn %s ip=%s: server ephemeral key: %v", id, remoteAddr, err)
		return
	}
	serverEph := EphemeralPublicText(serverKey)
	shared, err := SharedSecret(serverKey, clientPub)
	if err != nil {
		s.logf("conn %s ip=%s: shared secret device=%q: %v", id, remoteAddr, hello.DeviceID, err)
		return
	}
	welcome, err := json.Marshal(welcomeMessage{
		T:      "welcome",
		V:      ProtocolVersion,
		HV:     HandshakeVersion,
		SNonce: sNonce,
		Eph:    serverEph,
		// This host accepts a second stream on the connection it just admitted,
		// so a client may put its next logical connection there instead of
		// dialing another one. Older peers ignore the field; older hosts omit
		// it and the client keeps one connection per logical connection.
		Streams: !s.legacySingleStream,
		Proof:   base64.RawURLEncoding.EncodeToString(WelcomeProof(device.PSK, HandshakeVersion, hello.DeviceID, hello.CNonce, sNonce, hello.Eph, serverEph)),
	})
	if err != nil {
		s.logf("conn %s ip=%s: encode welcome: %v", id, remoteAddr, err)
		return
	}
	_ = stream.SetWriteDeadline(deadline)
	_, err = stream.Write(append(welcome, '\n'))
	_ = stream.SetWriteDeadline(time.Time{})
	if err != nil {
		s.logf("conn %s ip=%s: write welcome: %v", id, remoteAddr, err)
		return
	}

	c2s, s2c := SessionKeys(device.PSK, HandshakeVersion, hello.DeviceID, hello.CNonce, sNonce, hello.Eph, serverEph, shared)
	deviceName := device.Name
	if hello.DeviceName != "" {
		deviceName = hello.DeviceName
	}
	c.castOnly.Store(hello.ScreenCast != nil)
	c.setCodec(c2s, s2c)
	if !s.authenticateConn(c, device, deviceName) {
		s.logf("conn %s ip=%s: device %q revoked during handshake", id, remoteAddr, device.ID)
		return
	}
	s.touchDevice(device.ID)
	if hello.ScreenCast != nil {
		c.serveScreenCast(*hello.ScreenCast)
		return
	}

	s.logf("conn %s ip=%s: authenticated device=%q name=%q conns=%d", id, remoteAddr, device.ID, deviceName, s.Connected())
	s.startServing(c, deviceName)
}

// startServing announces the host contract and runs the frame loop. Every
// authenticated connection ends here, whatever its transport.
func (s *Server) startServing(c *conn, deviceName string) {
	go c.writeLoop()
	version := s.cfg.Version
	if version == "" {
		version = ServerVersion
	}
	relayURL, room := s.relayEndpoint()
	helloEv := helloEvent{
		ServerVersion: version, DeviceName: deviceName, SyncEpoch: s.syncEpoch,
		Relay: relayURL, Room: room,
	}
	if s.cfg.HostAPI >= 0 {
		helloEv.HostAPI = s.cfg.HostAPI
		if helloEv.HostAPI == 0 {
			helloEv.HostAPI = model.HostAPIVersion
		}
		if (model.Caps{Version: helloEv.HostAPI}).HasChatRestart() {
			_, canRestart := s.backend.(ChatRestartBackend)
			helloEv.ChatRestart = &canRestart
		}
	}
	chatBlobImages := true
	helloEv.ChatBlobImages = &chatBlobImages
	chatAttachments := true
	helloEv.ChatAttachments = &chatAttachments
	helloEv.ScreenCast = screenCastCapabilityFor(c)
	helloEv.Domains = s.cfg.Domains
	if helloEv.Domains == 0 {
		helloEv.Domains = model.DomainsAll
	}
	if s.cfg.Hosts != nil {
		helloEv.Hosts = s.cfg.Hosts()
	}
	if backend, ok := s.backend.(HostBackend); ok {
		if h := backend.Host(); h != nil {
			helloEv.Domains |= h.Caps().Domains & model.DomainSchedules
		}
	}
	c.pushEvent("hello", helloEv)
	if c.local && s.cfg.OnPublishInterest != nil {
		s.cfg.OnPublishInterest()
	}
	s.readFrames(c)
}

// readFrames runs one connection's request loop until the stream ends.
func (s *Server) readFrames(c *conn) {
	stream := c.stream
	for {
		frame, err := readWireFrame(stream)
		if err != nil {
			s.logf("conn %s ip=%s: read frame: %v", c.id, c.remoteAddr, err)
			return
		}
		plaintext, err := c.codec.Open(DirectionC2S, frame)
		if err != nil {
			s.logf("conn %s ip=%s: frame open: %v", c.id, c.remoteAddr, err)
			return
		}
		var req request
		if err := json.Unmarshal(plaintext, &req); err != nil {
			c.respondError(0, "bad_request", "malformed request")
			continue
		}
		c.handleRequest(req)
	}
}

func (c *conn) writeLoop() {
	for {
		select {
		case <-c.done:
			return
		case frame := <-c.queue:
			_ = c.stream.SetWriteDeadline(time.Now().Add(2 * uiCallTimeout))
			if _, err := c.stream.Write(frame); err != nil {
				c.close()
				return
			}
		}
	}
}

func (c *conn) close() {
	c.closeOnce.Do(func() {
		close(c.done)
		c.stopGitWatch()
		if c.closeFn != nil && !c.closeDisarmed.Load() {
			c.closeFn()
		}
	})
}

func (c *conn) enqueue(frame []byte) {
	if frame == nil {
		return
	}
	select {
	case <-c.done:
		return
	case c.queue <- frame:
		return
	default:
	}
	// The frame is already sealed, so it cannot be dropped: the receiver
	// demands consecutive nonces and would reject every later frame. Close
	// the connection instead; the client reconnects and resyncs from a new
	// handshake.
	c.close()
}

func (c *conn) pushEvent(name string, data any) {
	raw, err := json.Marshal(event{Event: name, Data: data})
	if err != nil {
		return
	}
	c.pushRaw(raw)
}

// pushRaw seals one plaintext JSON message and queues it for the writer.
func (c *conn) pushRaw(raw []byte) {
	c.send(raw)
}

// setCodec installs the session keys. It runs under sendMu so Publish can
// never observe a half-initialized codec.
func (c *conn) setCodec(c2s, s2c []byte) {
	c.sendMu.Lock()
	c.codec = NewFrameCodec(c2s, s2c)
	c.sendMu.Unlock()
}

// setPlainCodec installs the unencrypted codec of a same-user local socket.
func (c *conn) setPlainCodec() {
	c.sendMu.Lock()
	c.codec = plainFrameCodec{}
	c.sendMu.Unlock()
}

// ready reports whether the handshake installed the codec.
func (c *conn) ready() bool {
	if c.castOnly.Load() {
		return false
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	return c.codec != nil
}

// send seals a plaintext message and queues the frame in one critical
// section. Nonce order therefore equals queue order for every sender.
func (c *conn) send(raw []byte) {
	if c.castOnly.Load() {
		return
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	codec := c.codec
	if codec == nil {
		return
	}
	frame := codec.Seal(DirectionS2C, raw)
	if frame == nil {
		if c.srv != nil {
			c.srv.sealFailures.Add(1)
		}
		return
	}
	c.enqueue(frame)
}

func (c *conn) respond(id int64, result any) {
	raw, err := json.Marshal(response{ID: id, OK: true, Result: result})
	if err != nil {
		return
	}
	c.send(raw)
}

func (c *conn) respondError(id int64, code, message string) {
	raw, err := json.Marshal(response{ID: id, OK: false, Error: &protocolError{Code: code, Message: message}})
	if err != nil {
		return
	}
	c.send(raw)
}

func (c *conn) takeResync() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	resync := c.resync
	c.resync = false
	return resync
}

func (c *conn) setChat(chatID string, version uint64) {
	c.mu.Lock()
	c.chatWatch = chatSubscription{id: chatID, version: version, generation: c.chatWatch.generation + 1}
	c.settingsSig, c.commandsSig, c.btwSig, c.agentStatusSig = "", "", "", ""
	c.mu.Unlock()
	if c.srv != nil && c.srv.cfg.OnPublishInterest != nil {
		c.srv.cfg.OnPublishInterest()
	}
}

func (c *conn) chatState() chatSubscription {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.chatWatch
}

// pushSettings sends chat.settings when the projection differs from the one
// this connection last received, and stores the new signature. force pushes
// on a resync, where the client is expected to rebuild its whole view.
func (c *conn) pushSettings(chatID string, settings ChatSettings, force bool) {
	raw, err := json.Marshal(settings)
	if err != nil {
		return
	}
	sig := string(raw)
	c.mu.Lock()
	changed := force || c.settingsSig != sig
	if changed {
		c.settingsSig = sig
	}
	c.mu.Unlock()
	if changed {
		c.pushEvent("chat.settings", chatSettingsEvent{ChatID: chatID, Settings: settings})
	}
}

// pushChatCommands sends chat.commands when the projection differs from the
// one this connection last received, and stores the new signature. force
// pushes on a resync, where the client rebuilds its whole view.
func (c *conn) pushChatCommands(chatID string, commands ChatCommandsResult, force bool) {
	result := nonNilChatCommands(commands)
	raw, err := json.Marshal(result)
	if err != nil {
		return
	}
	sig := string(raw)
	c.mu.Lock()
	changed := force || c.commandsSig != sig
	if changed {
		c.commandsSig = sig
	}
	c.mu.Unlock()
	if changed {
		c.pushEvent("chat.commands", chatCommandsEvent{ChatID: chatID, ChatCommandsResult: result})
	}
}

// pushChatBtw sends chat.btw when the ephemeral side-query projection differs
// from what this connection last received.
func (c *conn) pushChatBtw(chatID string, btw ChatBtwState, force bool) {
	state := nonNilChatBtw(btw)
	state.ChatID = chatID
	raw, err := json.Marshal(state)
	if err != nil {
		return
	}
	sig := string(raw)
	c.mu.Lock()
	// Avoid pushing an empty closed state on initial open unless we previously
	// sent an open state or the client requested a resync with active content.
	if !state.Open && c.btwSig == "" && !force {
		c.mu.Unlock()
		return
	}
	changed := force || c.btwSig != sig
	if changed {
		c.btwSig = sig
	}
	c.mu.Unlock()
	if changed {
		c.pushEvent("chat.btw", state)
	}
}

// pushChatAgentStatus sends chat.agent_status when the chat's activities
// differ from what this connection last received.
func (c *conn) pushChatAgentStatus(chatID string, status ChatAgentStatus, force bool) {
	state := nonNilChatAgentStatus(status)
	state.ChatID = chatID
	raw, err := json.Marshal(state)
	if err != nil {
		return
	}
	sig := string(raw)
	empty := ChatActivityEmpty(state)
	c.mu.Lock()
	if empty && c.agentStatusSig == "" && !force {
		c.mu.Unlock()
		return
	}
	changed := force || c.agentStatusSig != sig
	if changed {
		c.agentStatusSig = sig
	}
	c.mu.Unlock()
	if changed {
		c.pushEvent("chat.agent_status", state)
	}
}

// The poll bounds of one chat.commands call. Discovery runs on the host's
// sidecar, which may have to start it first; these are variables so tests can
// shorten the wait.
var (
	chatCommandsPollEvery = 50 * time.Millisecond
	chatCommandsWait      = 6 * time.Second
)

// serveChatCommands answers one chat.commands on its own goroutine. A loaded
// state is returned as it is, and a failure too unless the client asked for a
// refresh; otherwise it asks the host to refresh and polls the read-only
// snapshot until the sidecar answers or the wait runs out. A timeout is an
// ordinary result with a readable Error, not a protocol error: the client can
// show its cache and let the person retry.
func (c *conn) serveChatCommands(id int64, backend ChatCommandsBackend, chatID, projectID, engine string, refresh bool) {
	useProject := chatID == ""
	projBackend, hasProjectBackend := backend.(ProjectCommandsBackend)
	snapshot := func() (ChatCommandsResult, error, bool) {
		var result ChatCommandsResult
		var callErr error
		if useProject {
			if !hasProjectBackend {
				return ChatCommandsResult{}, ErrUnsupported, true
			}
			if !c.srv.callUI(func() { result, callErr = projBackend.ProjectCommandsSnapshot(projectID, engine) }) {
				return ChatCommandsResult{}, nil, false
			}
			return result, callErr, true
		}
		if !c.srv.callUI(func() { result, callErr = backend.ChatCommandsSnapshot(chatID) }) {
			return ChatCommandsResult{}, nil, false
		}
		return result, callErr, true
	}
	result, callErr, ok := snapshot()
	if !ok {
		c.respondError(id, "not_ready", "desktop is busy")
		return
	}
	if !useProject && errors.Is(callErr, ErrUnknownChat) && hasProjectBackend && (projectID != "" || engine != "") {
		useProject = true
		result, callErr, ok = snapshot()
		if !ok {
			c.respondError(id, "not_ready", "desktop is busy")
			return
		}
	}
	if callErr != nil {
		c.respondError(id, errorCode(callErr), callErr.Error())
		return
	}
	if result.Loaded || (result.Error != "" && !refresh) {
		c.respond(id, nonNilChatCommands(result))
		return
	}
	if !c.srv.callUI(func() {
		if useProject {
			callErr = projBackend.RefreshProjectCommands(projectID, engine)
		} else {
			callErr = backend.RefreshChatCommands(chatID)
		}
	}) {
		c.respondError(id, "not_ready", "desktop is busy")
		return
	}
	if callErr != nil {
		c.respondError(id, errorCode(callErr), callErr.Error())
		return
	}
	deadline := time.Now().Add(chatCommandsWait)
	for time.Now().Before(deadline) {
		select {
		case <-c.done:
			return
		case <-time.After(chatCommandsPollEvery):
		}
		result, callErr, ok = snapshot()
		if !ok {
			c.respondError(id, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(id, errorCode(callErr), callErr.Error())
			return
		}
		if result.Loaded || result.Error != "" {
			c.respond(id, nonNilChatCommands(result))
			return
		}
	}
	result.Error = "命令加载超时"
	c.respond(id, nonNilChatCommands(result))
}

// pushChatOpen answers a chat.open. A client that echoes the matching server
// epoch and a version equal to the stored projection gets a delta; everyone
// else gets the full snapshot exactly as before. A client that has acked
// projections before must also have acked the version it claims: the send
// watermark is not proof that the projection reached it.
func (s *Server) pushChatOpen(c *conn, chatID string, chat ChatSnapshot, haveVersion uint64, epoch string) {
	deviceID := c.authenticatedDeviceID()
	prev, seen := s.chatSeen(deviceID, chatID)
	capable := epoch != "" || (seen && prev.delta)
	if haveVersion != 0 && epoch != "" && epoch == s.syncEpoch && seen && prev.version == haveVersion &&
		(!prev.ackSeen || prev.acked == haveVersion) {
		if s.pushChatDelta(c, chatID, prev, chat) {
			s.rememberChat(deviceID, chatID, chat, true)
			return
		}
	}
	c.pushEvent("chat", chatEvent{
		ChatID: chatID, Version: chat.Version,
		Items: nonNilItems(chat.Items), Truncated: chat.Truncated,
		ObservedRepo: chat.ObservedRepo, ObservedWorktree: chat.ObservedWorktree,
		ObservedRev: chat.ObservedRev,
	})
	s.rememberChat(deviceID, chatID, chat, capable)
}

// pushChatUpdate is Publish's chat branch. Devices that have identified as
// delta-aware receive a delta from their stored projection; clients that
// never sent a sync epoch keep receiving full snapshots.
func (s *Server) pushChatUpdate(c *conn, chatID string, chat ChatSnapshot) {
	deviceID := c.authenticatedDeviceID()
	if prev, ok := s.chatSeen(deviceID, chatID); ok && prev.delta {
		if s.pushChatDelta(c, chatID, prev, chat) {
			s.rememberChat(deviceID, chatID, chat, true)
			return
		}
	}
	c.pushEvent("chat", chatEvent{
		ChatID: chatID, Version: chat.Version,
		Items: nonNilItems(chat.Items), Truncated: chat.Truncated,
		ObservedRepo: chat.ObservedRepo, ObservedWorktree: chat.ObservedWorktree,
		ObservedRev: chat.ObservedRev,
	})
	// The false capability is merged with the stored one, so a device that
	// already proved it understands deltas stays eligible.
	s.rememberChat(deviceID, chatID, chat, false)
}

// pushChatDelta sends an incremental update when it fits one frame, and
// reports whether it did. An oversize delta falls back to the full event,
// which is what the old protocol sent on every change.
func (s *Server) pushChatDelta(c *conn, chatID string, prev deviceChatSeen, chat ChatSnapshot) bool {
	delta := buildChatDelta(chatID, prev, chat)
	raw, err := json.Marshal(delta)
	if err != nil || len(raw) > maxEventBodyBytes {
		return false
	}
	c.pushEvent("chat.delta", delta)
	return true
}

// buildChatDelta compares the stored projection with the current snapshot.
// Missing IDs are generally only removals when the snapshot is complete: with a
// truncated tail they simply fell out of the window. Ephemeral stream reply
// IDs (as:…) live only in the live tail and never in document history, so once
// they drop out of any snapshot they must be removed.
func buildChatDelta(chatID string, prev deviceChatSeen, chat ChatSnapshot) chatDeltaEvent {
	delta := chatDeltaEvent{
		ChatID:           chatID,
		BaseVersion:      prev.version,
		Version:          chat.Version,
		Upsert:           []ChatItem{},
		ObservedRepo:     chat.ObservedRepo,
		ObservedWorktree: chat.ObservedWorktree,
		ObservedRev:      chat.ObservedRev,
	}
	prevByID := make(map[string]ChatItem, len(prev.items))
	for _, item := range prev.items {
		prevByID[item.ID] = item
	}
	current := make(map[string]ChatItem, len(chat.Items))
	overlap := 0
	for _, item := range chat.Items {
		current[item.ID] = item
		if _, ok := prevByID[item.ID]; ok {
			overlap++
		}
	}

	// Fewer than half the current IDs were known: the client is looking at a
	// different slice of history, so replace the thread rather than append.
	reset := len(chat.Items) > 0 && overlap*2 < len(chat.Items)
	if reset {
		delta.Reset = true
		delta.Upsert = nonNilItems(chat.Items)
	} else {
		for _, item := range chat.Items {
			if old, ok := prevByID[item.ID]; !ok || !chatItemsEqual(old, item) {
				delta.Upsert = append(delta.Upsert, item)
			}
		}
	}
	if !chat.Truncated || reset {
		for id := range prevByID {
			if _, ok := current[id]; !ok {
				delta.Remove = append(delta.Remove, id)
			}
		}
	} else {
		// Even in a truncated window, an ephemeral stream row (as:…) lives only
		// in the live tail and never in document history: once it stops
		// appearing in the snapshot it has been retired into its document row
		// (or discarded) and must be removed so the client does not show both.
		for id := range prevByID {
			if _, ok := current[id]; !ok && core.IsStreamReplyID(id) {
				delta.Remove = append(delta.Remove, id)
			}
		}
	}
	sort.Strings(delta.Remove)
	return delta
}

// chatItemsEqual compares two projections. ChatItem holds slices and a map,
// so it is no longer comparable as a whole; every field is checked here.
func chatItemsEqual(a, b ChatItem) bool {
	if a.ID != b.ID || a.ReplyTo != b.ReplyTo || a.Kind != b.Kind || a.Text != b.Text || a.RunID != b.RunID ||
		a.ToolName != b.ToolName || a.ToolDetail != b.ToolDetail || a.ToolSummary != b.ToolSummary ||
		a.ToolDone != b.ToolDone || a.ToolOK != b.ToolOK || a.ToolUnknown != b.ToolUnknown ||
		a.PermissionID != b.PermissionID || a.PermissionState != b.PermissionState ||
		a.PermissionNote != b.PermissionNote || a.PermissionError != b.PermissionError ||
		a.HasImages != b.HasImages || a.HasAttachments != b.HasAttachments ||
		// The exec fields are host-owned state that moves without any other
		// field changing (running -> interrupted, attempt bumps, a retry's
		// error text). Without them a delta silently drops the row and the
		// phone keeps showing a turn that already settled.
		a.ExecState != b.ExecState || a.ExecAttempt != b.ExecAttempt ||
		a.ExecError != b.ExecError {
		return false
	}
	if !chatQuestionsEqual(a.Questions, b.Questions) || !chatAnswersEqual(a.QuestionAnswers, b.QuestionAnswers) {
		return false
	}
	if len(a.Images) != len(b.Images) {
		return false
	}
	for i := range a.Images {
		if a.Images[i] != b.Images[i] {
			return false
		}
	}
	if len(a.Attachments) != len(b.Attachments) {
		return false
	}
	for i := range a.Attachments {
		if a.Attachments[i] != b.Attachments[i] {
			return false
		}
	}
	return true
}

// chatQuestionsEqual compares two question lists, options included.
func chatQuestionsEqual(a, b []ChatQuestion) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Header != b[i].Header || a[i].Question != b[i].Question ||
			a[i].MultiSelect != b[i].MultiSelect || len(a[i].Options) != len(b[i].Options) {
			return false
		}
		for j := range a[i].Options {
			if a[i].Options[j] != b[i].Options[j] {
				return false
			}
		}
	}
	return true
}

// chatAnswersEqual compares two settled answer maps.
func chatAnswersEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for question, answer := range a {
		if other, ok := b[question]; !ok || other != answer {
			return false
		}
	}
	return true
}

// chatSeen returns the projection last pushed to a device for this chat.
func (s *Server) chatSeen(deviceID, chatID string) (deviceChatSeen, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen, ok := s.seen[seenKey{deviceID: deviceID, chatID: chatID}]
	if !ok {
		return deviceChatSeen{}, false
	}
	return seen, true
}

// rememberChat stores the projection just sent. The map is capped so a long
// tail of abandoned devices or chats cannot grow it without bound. The ack
// cursor survives a newer projection: it names what the device holds, and a
// later ack can only move it forward.
func (s *Server) rememberChat(deviceID, chatID string, chat ChatSnapshot, delta bool) {
	items := append([]ChatItem(nil), chat.Items...)
	key := seenKey{deviceID: deviceID, chatID: chatID}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, exists := s.seen[key]
	if exists && old.version > chat.Version {
		// A slower sender finished after a newer projection was stored.
		return
	}
	if !exists {
		if s.deviceChatCountLocked(deviceID) >= maxChatSeenChats {
			s.evictOldestChatLocked(deviceID)
		}
		if s.deviceChatCountLocked(deviceID) == 0 &&
			s.deviceCountLocked() >= maxChatSeenDevices {
			s.evictOldestDeviceLocked()
		}
	}
	delta = delta || old.delta
	s.seenSeq++
	s.seen[key] = deviceChatSeen{
		version:          chat.Version,
		acked:            old.acked,
		ackSeen:          old.ackSeen,
		items:            items,
		truncated:        chat.Truncated,
		delta:            delta,
		touched:          s.seenSeq,
		observedRepo:     chat.ObservedRepo,
		observedWorktree: chat.ObservedWorktree,
		observedRev:      chat.ObservedRev,
	}
}

// ackChat records the version a device confirmed applying. A version behind
// the send watermark means a pushed projection never reached the device: the
// stored snapshot at the send watermark is pushed back as a full chat event,
// so the next delta has a base the device actually holds. An ack for a chat
// this connection no longer watches only moves the cursor; the next chat.open
// sees the gap and answers with the full snapshot.
func (s *Server) ackChat(c *conn, chatID string, version uint64) {
	deviceID := c.authenticatedDeviceID()
	key := seenKey{deviceID: deviceID, chatID: chatID}
	s.mu.Lock()
	prev, ok := s.seen[key]
	if !ok {
		s.mu.Unlock()
		return
	}
	if version > prev.version {
		// The device cannot hold more than was sent; a stale or hostile claim
		// must not move the cursor past the projection the server can diff.
		version = prev.version
	}
	if version > prev.acked || !prev.ackSeen {
		prev.acked = version
	}
	prev.ackSeen = true
	// A device that acknowledges a projection understands versioned
	// projections, so later pushes may use the incremental form.
	prev.delta = true
	s.seenSeq++
	prev.touched = s.seenSeq
	s.seen[key] = prev
	s.mu.Unlock()

	if version >= prev.version {
		return
	}
	// The repair shares chatSendMu with Publish so a full snapshot can never
	// be queued after a delta built on a newer projection.
	c.chatSendMu.Lock()
	defer c.chatSendMu.Unlock()
	if c.chatState().id != chatID {
		return
	}
	latest, ok := s.chatSeen(deviceID, chatID)
	if !ok || version >= latest.version {
		return
	}
	c.pushEvent("chat", chatEvent{
		ChatID: chatID, Version: latest.version,
		Items: nonNilItems(latest.items), Truncated: latest.truncated,
	})
}

func (s *Server) deviceChatCountLocked(deviceID string) int {
	count := 0
	for key := range s.seen {
		if key.deviceID == deviceID {
			count++
		}
	}
	return count
}

func (s *Server) deviceCountLocked() int {
	devices := make(map[string]struct{}, len(s.seen))
	for key := range s.seen {
		devices[key.deviceID] = struct{}{}
	}
	return len(devices)
}

func (s *Server) evictOldestChatLocked(deviceID string) {
	var oldest seenKey
	var oldestTouched uint64
	found := false
	for key, seenByChat := range s.seen {
		if key.deviceID != deviceID {
			continue
		}
		if !found || seenByChat.touched < oldestTouched {
			oldest = key
			oldestTouched = seenByChat.touched
			found = true
		}
	}
	if found {
		delete(s.seen, oldest)
	}
}

func (s *Server) evictOldestDeviceLocked() {
	var oldestDevice string
	var oldestTouched uint64
	found := false
	for key, seenByChat := range s.seen {
		if !found || seenByChat.touched < oldestTouched {
			oldestDevice = key.deviceID
			oldestTouched = seenByChat.touched
			found = true
		}
	}
	if !found {
		return
	}
	for key := range s.seen {
		if key.deviceID == oldestDevice {
			delete(s.seen, key)
		}
	}
}

func (c *conn) setRun(runID string, now time.Time) {
	c.mu.Lock()
	c.runID = runID
	c.lastTerminalAt = now.Add(-terminalPushInterval)
	c.lastTerminalText = ""
	c.mu.Unlock()
}

func (c *conn) clearRun() {
	c.mu.Lock()
	c.runID = ""
	c.mu.Unlock()
}

// shellStatusSig identifies the non-text part of a shell projection, so a
// Publish tick can tell a real state change from a repeated reading.
func shellStatusSig(status ShellStatusResult) string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%t",
		status.State, status.Status, status.Host, status.Cwd, status.Running)
}

// setShellWatch marks this connection as mirroring the personal shell. The
// watch response just carried the current projection, so a resync push right
// after it would only repeat bytes the client already has.
func (c *conn) setShellWatch(shell ShellTextResult) {
	c.mu.Lock()
	c.shellWatched = true
	c.lastShellAt = time.Now()
	c.lastShellSig = shellStatusSig(shell.ShellStatusResult)
	c.lastShellText = shell.Text
	c.mu.Unlock()
}

func (c *conn) clearShellWatch() {
	c.mu.Lock()
	c.shellWatched = false
	c.lastShellSig = ""
	c.lastShellText = ""
	c.mu.Unlock()
}

func (c *conn) respondTerminalAttach(id int64, runID string, result ShellAttachResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.termAttached == nil {
		c.termAttached = make(map[string]*terminalAttachment)
	}
	c.respond(id, result)
	c.termAttached[runID] = &terminalAttachment{runID: runID}
}

// clearTerminalAttach stops streaming one screen for this connection.
func (c *conn) clearTerminalAttach(runID string) {
	c.mu.Lock()
	delete(c.termAttached, runID)
	c.mu.Unlock()
}

// terminalAttachment reports whether this connection streams one screen as VT
// frames.
func (c *conn) terminalAttachment(runID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.termAttached[runID]
	return ok
}

func (c *conn) dueTerminalAttachments(now time.Time) []*terminalAttachment {
	c.mu.Lock()
	defer c.mu.Unlock()
	due := make([]*terminalAttachment, 0, len(c.termAttached))
	for _, attachment := range c.termAttached {
		if now.Sub(attachment.lastFrameAt) >= shellFrameInterval {
			attachment.lastFrameAt = now
			due = append(due, attachment)
		}
	}
	sort.Slice(due, func(i, j int) bool { return due[i].runID < due[j].runID })
	return due
}

// takeTerminalAttachments removes and returns every screen this connection
// streams, so a torn-down connection frees each host-side screen exactly once.
func (c *conn) takeTerminalAttachments() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	keys := make([]string, 0, len(c.termAttached))
	for runID := range c.termAttached {
		keys = append(keys, runID)
	}
	c.termAttached = make(map[string]*terminalAttachment)
	sort.Strings(keys)
	return keys
}

// releaseTerminalAttach frees the screens a connection owned. The detach is
// posted rather than waited for: the connection is already gone, and the UI
// thread may be stopping, where callUI would only stall the socket's teardown.
func (s *Server) releaseTerminalAttach(c *conn, sessions TerminalSessionBackend) {
	keys := c.takeTerminalAttachments()
	if sessions == nil {
		return
	}
	for _, runID := range keys {
		runID := runID
		if !sessions.Serves(runID) {
			continue
		}
		s.post(func() { sessions.Detach(c.id, runID) })
	}
}

// publishTerminalFrames pushes what brings each attached client's terminal to
// what the host shows now, at most once per shellFrameInterval per screen. One
// connection may stream the personal shell ("") and any number of runs; each
// keeps its own throttle.
//
// A frame larger than one wire frame travels as consecutive events whose Data
// the client's terminal reads as one byte stream, exactly as before, and only
// the first event names the size. A screen that ended (a run's terminal sets
// Closed) reports that once, with its exit facts, on the last event or on an
// event of its own when nothing was left to draw.
// pushTerminalFrame sends one screen's frame as consecutive events, keeping the
// size on the first one and the end facts on the last.
func (c *conn) pushTerminalFrame(runID string, frame ShellFrame) {
	event := terminalFrameEvent(runID)
	closed := frame.Closed
	frame.Closed = false
	first := true
	for len(frame.Data) > 0 {
		n := min(len(frame.Data), MaxShellFrameBytes)
		part := ShellFrame{Data: frame.Data[:n], AtMS: frame.AtMS, RunID: runID}
		if first {
			part.Cols, part.Rows = frame.Cols, frame.Rows
			first = false
		}
		frame.Data = frame.Data[n:]
		if len(frame.Data) == 0 && closed {
			part.Closed = true
			part.ExitCode = frame.ExitCode
			part.Error = frame.Error
		}
		c.pushEvent(event, part)
	}
	if !closed {
		return
	}
	if !first {
		return
	}
	// The screen ended with nothing left to draw: the end travels as its own
	// event, with the exit facts.
	c.pushEvent(event, ShellFrame{
		RunID: runID, Closed: true, ExitCode: frame.ExitCode,
		Error: frame.Error, AtMS: frame.AtMS,
	})
}

// publishShell pushes the personal shell projection when it changed since
// this connection's last event, at most once per shellPushInterval. It never
// touches the run terminal subscription. An attached connection already gets
// the screen as frames, so only the status travels: the host does not read
// the emulator's text for it at all.
// callUI posts fn to the UI thread and waits for it. It reports false on
// timeout; callers must not read captured results after a false return.
func (s *Server) callUI(fn func()) bool {
	done := make(chan struct{})
	var timedOut atomic.Bool
	s.post(func() {
		defer close(done)
		if timedOut.Load() {
			return
		}
		fn()
	})
	select {
	case <-done:
		return true
	case <-time.After(uiCallTimeout):
		timedOut.Store(true)
		return false
	}
}

func syncTrace(raw string) string {
	if len(raw) == 8 {
		if _, err := hex.DecodeString(raw); err == nil {
			return raw
		}
	}
	return "-"
}

// callSyncUI measures both parts of a sync-related UI call. A timed-out
// callback can still run later, so log completion inside the callback.
func (c *conn) callSyncUI(req request, messages int, fn func() error) (bool, error) {
	const slow = 250 * time.Millisecond
	trace := syncTrace(req.Trace)
	queued := time.Now()
	var started atomic.Bool
	var callErr error
	ok := c.srv.callUI(func() {
		start := time.Now()
		started.Store(true)
		callErr = fn()
		elapsed := time.Since(start)
		wait := start.Sub(queued)
		if wait+elapsed >= slow || callErr != nil {
			code := "ok"
			if callErr != nil {
				code = errorCode(callErr)
			}
			c.srv.logf("rpc method=%s client=%s id=%d conn=%s messages=%d params_bytes=%d status=completed code=%s ui_queue_ms=%d ui_exec_ms=%d",
				req.Method, trace, req.ID, c.id, messages, len(req.Params), code, wait.Milliseconds(), elapsed.Milliseconds())
		}
	})
	if !ok {
		c.srv.logf("rpc method=%s client=%s id=%d conn=%s messages=%d params_bytes=%d status=timeout code=not_ready ui_started=%t ui_wait_ms=%d",
			req.Method, trace, req.ID, c.id, messages, len(req.Params), started.Load(), time.Since(queued).Milliseconds())
		return false, nil
	}
	return true, callErr
}

// blobChunkCount reports the chunk-map entries held across every in-progress
// transfer on this connection.
func (c *conn) blobChunkCount() int {
	total := 0
	for _, t := range c.blobTransfers {
		total += len(t.chunks)
	}
	return total
}

// addBlobChunk folds one blob.put chunk into this connection's transfer and
// returns the assembled bytes when the chunk completes it. Assembly is keyed
// by transfer_id, so chunks may arrive in any order and an identical
// duplicate is a no-op; a contradicting duplicate or a final chunk that
// leaves a gap is refused. The map is touched only by the connection's read
// loop.
func (c *conn) addBlobChunk(id, transferID string, seq uint64, final bool, data []byte) ([]byte, error) {
	t := c.blobTransfers[transferID]
	if t == nil {
		if len(c.blobTransfers) >= maxBlobTransfers {
			return nil, errors.New("too many concurrent blob transfers")
		}
		t = &blobTransfer{id: id, chunks: make(map[uint64][]byte)}
		c.blobTransfers[transferID] = t
	}
	if t.id != id {
		return nil, errors.New("transfer_id belongs to another blob")
	}
	if t.hasFinal && seq > t.final {
		return nil, errors.New("chunk after the final chunk")
	}
	if existing, ok := t.chunks[seq]; ok {
		if !bytes.Equal(existing, data) {
			return nil, errors.New("duplicate chunk carries different bytes")
		}
	} else {
		// Bound the map itself: the byte cap alone allows a hostile client to
		// add millions of tiny entries before the assembled size grows.
		if len(t.chunks) >= maxBlobChunksPerTransfer {
			delete(c.blobTransfers, transferID)
			return nil, fmt.Errorf("transfer exceeds %d chunks", maxBlobChunksPerTransfer)
		}
		if c.blobChunkCount() >= maxBlobChunksPerConn {
			delete(c.blobTransfers, transferID)
			return nil, errors.New("connection has too many pending blob chunks")
		}
		if t.size+int64(len(data)) > MaxBlobBytes {
			delete(c.blobTransfers, transferID)
			return nil, fmt.Errorf("blob exceeds %d MiB", MaxBlobBytes>>20)
		}
		t.chunks[seq] = append([]byte(nil), data...)
		t.size += int64(len(data))
	}
	if !final {
		return nil, nil
	}
	if t.hasFinal && seq != t.final {
		delete(c.blobTransfers, transferID)
		return nil, errors.New("conflicting final chunk")
	}
	for got := range t.chunks {
		if got > seq {
			// The client says the blob ends here, but it already sent a later
			// sequence. The transfer cannot be completed; start over.
			delete(c.blobTransfers, transferID)
			return nil, errors.New("final chunk is not the last sequence")
		}
	}
	t.hasFinal, t.final = true, seq
	if uint64(len(t.chunks)) != seq+1 {
		// Keep the transfer: the client can send the missing chunks and
		// repeat the same final chunk.
		return nil, errors.New("final chunk arrived before its earlier chunks")
	}
	out := make([]byte, 0, t.size)
	for i := uint64(0); i <= seq; i++ {
		chunk, ok := t.chunks[i]
		if !ok {
			return nil, errors.New("final chunk arrived before its earlier chunks")
		}
		out = append(out, chunk...)
	}
	delete(c.blobTransfers, transferID)
	return out, nil
}

// queuedSyncMessage is one message of a paged sync reply plus its encoded
// size, kept so draining a later page does not re-marshal the whole tail.
type queuedSyncMessage struct {
	msg  localsync.Message
	size int
}

// encodeSyncMessages measures every message once for paging and the queue
// budget.
func encodeSyncMessages(messages []localsync.Message) ([]queuedSyncMessage, error) {
	encoded := make([]queuedSyncMessage, 0, len(messages))
	for _, msg := range messages {
		raw, err := json.Marshal(msg)
		if err != nil {
			return nil, fmt.Errorf("encode %s message: %w", msg.Type, err)
		}
		encoded = append(encoded, queuedSyncMessage{msg: msg, size: len(raw)})
	}
	return encoded, nil
}

// takeSyncPage takes the longest prefix of q whose encoded messages fit
// budget. A single message larger than the budget travels alone in its page.
func takeSyncPage(q []queuedSyncMessage, budget int) ([]localsync.Message, []queuedSyncMessage) {
	page := make([]localsync.Message, 0, len(q))
	total := 0
	n := 0
	for n < len(q) {
		size := q[n].size
		if len(page) > 0 && total+size > budget {
			break
		}
		page = append(page, q[n].msg)
		total += size
		n++
	}
	return page, q[n:]
}

// wrapSyncResult optionally zstd-compresses a sync reply page when the client
// advertised accept_zstd and compression reduces the wire size.
func wrapSyncResult(page []localsync.Message, more bool, acceptZstd bool) SyncResult {
	if acceptZstd {
		if compressed, ok, err := EncodeSyncMessagesZstd(page); err == nil && ok {
			return SyncResult{
				Messages:     []localsync.Message{},
				MessagesZstd: compressed,
				More:         more,
			}
		}
	}
	return SyncResult{Messages: page, More: more}
}

// queueSyncReply pages out a backend reply. The first page is returned now
// and the tail is queued for the empty-batch drain; a tail beyond
// syncReplyQueueBytes is refused so one connection cannot pin unbounded
// memory. When acceptZstd is true and the whole reply compresses within one
// frame budget, it is returned in a single compressed response without paging.
func (c *conn) queueSyncReply(messages []localsync.Message, acceptZstd bool) (SyncResult, error) {
	if acceptZstd && len(messages) > 0 {
		if compressed, ok, err := EncodeSyncMessagesZstd(messages); err == nil && ok {
			c.mu.Lock()
			c.syncPending = nil
			c.mu.Unlock()
			return SyncResult{
				Messages:     []localsync.Message{},
				MessagesZstd: compressed,
				More:         false,
			}, nil
		}
	}
	encoded, err := encodeSyncMessages(messages)
	if err != nil {
		return SyncResult{}, err
	}
	page, rest := takeSyncPage(encoded, syncReplyPageBytes)
	queued := 0
	for _, item := range rest {
		queued += item.size
	}
	if queued > syncReplyQueueBytes {
		return SyncResult{}, fmt.Errorf("%w: reply leaves %d KiB queued, limit %d KiB",
			ErrSyncBacklog, queued>>10, syncReplyQueueBytes>>10)
	}
	c.mu.Lock()
	c.syncPending = rest
	c.mu.Unlock()
	return wrapSyncResult(page, len(rest) > 0, acceptZstd), nil
}

// drainSyncPage returns the next queued page of the current reply, if any.
func (c *conn) drainSyncPage(acceptZstd bool) SyncResult {
	c.mu.Lock()
	page, rest := takeSyncPage(c.syncPending, syncReplyPageBytes)
	c.syncPending = rest
	c.mu.Unlock()
	return wrapSyncResult(page, len(rest) > 0, acceptZstd)
}

// syncReplyPending reports whether an undrained tail is waiting.
func (c *conn) syncReplyPending() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.syncPending) > 0
}

func (c *conn) handleRequest(req request) {
	s := c.srv
	if s.backend == nil {
		c.respondError(req.ID, "not_ready", "desktop is not ready")
		return
	}
	// A backend that serves the host interface registers LocalHost's methods
	// here, once: adding a method to a domain and its table entry is the whole
	// server change. Fixture backends keep the older optional interfaces
	// below.
	if c.handleHostMethod(req, s.backend) {
		return
	}
	if c.handleSSHResourceMethod(req, s.backend) {
		return
	}
	switch req.Method {
	case LocalMobileMethod:
		c.handleLocalMobile(req)

	case "git.watch":
		c.serveGitWatch(req)
	case "git.unwatch":
		c.stopGitWatch()
		c.respond(req.ID, map[string]any{})

	case "screen_cast.windows":
		c.respondScreenCastWindows(req.ID)
	case "screen_cast.apps":
		c.respondScreenCastApps(req.ID)

	case "chat.open":
		var params struct {
			ChatID      string `json:"chat_id"`
			HaveVersion uint64 `json:"have_version"`
			SyncEpoch   string `json:"sync_epoch"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		var snapshot ChatSnapshot
		var resolveImages func([]ChatItem)
		var settings ChatSettings
		var settingsErr error
		var callErr error
		if !s.callUI(func() {
			if err := s.backend.SubscribeChat(params.ChatID); err != nil {
				callErr = err
				return
			}
			snapshot, resolveImages, callErr = captureChat(s.backend, params.ChatID)
			if callErr != nil {
				return
			}
			settings, settingsErr = s.backend.ChatSettings(params.ChatID)
		}) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		snapshot = completeChatSnapshot(params.ChatID, snapshot, resolveImages)
		c.chatSendMu.Lock()
		c.setChat(params.ChatID, snapshot.Version)
		c.respond(req.ID, map[string]any{})
		s.pushChatOpen(c, params.ChatID, snapshot, params.HaveVersion, params.SyncEpoch)
		if settingsErr == nil {
			c.pushSettings(params.ChatID, settings, true)
		}
		c.chatSendMu.Unlock()

	case "chat.close":
		c.chatSendMu.Lock()
		c.setChat("", 0)
		c.respond(req.ID, map[string]any{})
		c.chatSendMu.Unlock()

	case "chat.ack":
		var params struct {
			ChatID  string `json:"chat_id"`
			Version uint64 `json:"version"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		c.respond(req.ID, map[string]any{})
		s.ackChat(c, params.ChatID, params.Version)

	case "chat.mark_read":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		reader, ok := s.backend.(ChatReadBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat read state is not supported")
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = reader.MarkChatRead(params.ChatID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.presentation":
		var params struct {
			ChatID   string  `json:"chat_id"`
			Title    *string `json:"title,omitempty"`
			Archived *bool   `json:"archived,omitempty"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		if params.Title == nil && params.Archived == nil {
			c.respondError(req.ID, "bad_request", "nothing to change")
			return
		}
		writer, ok := s.backend.(ChatPresentationBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat presentation is not supported")
			return
		}
		want := ChatPresentation{Title: params.Title, Archived: params.Archived}
		var callErr error
		if !s.callUI(func() { callErr = writer.UpdateChatPresentation(params.ChatID, want) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.send":
		var params struct {
			ChatID      string                 `json:"chat_id"`
			Text        string                 `json:"text"`
			ItemID      string                 `json:"item_id"`
			ClientMsgID string                 `json:"client_msg_id"`
			Images      []ChatImageUpload      `json:"images"`
			Attachments []ChatAttachmentUpload `json:"attachments"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		if params.ItemID != "" && !validChatItemID(params.ItemID) {
			c.respondError(req.ID, "bad_request", "invalid item_id")
			return
		}
		if params.ClientMsgID != "" && !validChatItemID(params.ClientMsgID) {
			c.respondError(req.ID, "bad_request", "invalid client_msg_id")
			return
		}
		if msg := chatSendError(params.Text, params.Images, params.Attachments); msg != "" {
			c.respondError(req.ID, "bad_request", msg)
			return
		}
		if params.ClientMsgID != "" && s.isClientMsgSeen(params.ChatID, params.ClientMsgID) {
			c.respond(req.ID, map[string]any{})
			return
		}
		ok, callErr := c.callSyncUI(req, 0, func() error {
			if params.ClientMsgID != "" && s.isClientMsgSeen(params.ChatID, params.ClientMsgID) {
				return nil
			}
			err := s.backend.Send(params.ChatID, params.Text, params.ItemID, params.Images, params.Attachments)
			if err == nil && params.ClientMsgID != "" {
				s.markClientMsgSeen(params.ChatID, params.ClientMsgID)
			}
			return err
		})
		if !ok {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.interrupt":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = s.backend.InterruptChat(params.ChatID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.commands":
		var params struct {
			ChatID    string `json:"chat_id"`
			ProjectID string `json:"project_id"`
			Engine    string `json:"engine"`
			Refresh   bool   `json:"refresh"`
		}
		if err := decodeParams(req.Params, &params); err != nil || (params.ChatID == "" && params.ProjectID == "" && params.Engine == "") {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		backend, ok := s.backend.(ChatCommandsBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat.commands is unavailable")
			return
		}
		// Discovery may start a sidecar on the host, so it runs off this
		// connection's read loop: the same socket still carries the
		// watched chat's deltas while the answer is being produced.
		go c.serveChatCommands(req.ID, backend, params.ChatID, params.ProjectID, params.Engine, params.Refresh)

	case "chat.btw.send":
		var params struct {
			ChatID string `json:"chat_id"`
			Text   string `json:"text"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" || strings.TrimSpace(params.Text) == "" {
			c.respondError(req.ID, "bad_request", "chat_id and text required")
			return
		}
		backend, ok := s.backend.(ChatBtwBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat.btw is unavailable")
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = backend.SendChatBtw(params.ChatID, params.Text) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.btw.interrupt":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		backend, ok := s.backend.(ChatBtwBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat.btw is unavailable")
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = backend.InterruptChatBtw(params.ChatID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.btw.close":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		backend, ok := s.backend.(ChatBtwBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat.btw is unavailable")
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = backend.CloseChatBtw(params.ChatID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.restart", "chat.refresh_models":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		var action func(string) error
		if req.Method == "chat.refresh_models" {
			if backend, ok := s.backend.(interface{ RefreshChatModels(string) error }); ok {
				action = backend.RefreshChatModels
			}
		} else if backend, ok := s.backend.(ChatRestartBackend); ok {
			action = backend.RestartChat
		}
		if action == nil {
			c.respondError(req.ID, "unsupported", req.Method+" is unavailable")
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = action(params.ChatID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.settings":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		var settings ChatSettings
		var callErr error
		if !s.callUI(func() { settings, callErr = s.backend.ChatSettings(params.ChatID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, settings)

	case "chat.set_model", "chat.set_effort", "chat.set_permission", "chat.set_engine":
		var params struct {
			ChatID string `json:"chat_id"`
			Value  string `json:"value"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		var setter func(chatID, value string) error
		switch req.Method {
		case "chat.set_model":
			setter = s.backend.SetChatModel
		case "chat.set_effort":
			setter = s.backend.SetChatEffort
		case "chat.set_engine":
			if !validEngineValue(params.Value) {
				c.respondError(req.ID, "bad_request", "unknown engine")
				return
			}
			setter = s.backend.SetChatEngine
		default:
			if !validPermissionModeValue(params.Value) {
				c.respondError(req.ID, "bad_request", "unknown permission mode")
				return
			}
			setter = s.backend.SetChatPermission
		}
		var settings ChatSettings
		var callErr error
		var unknownEffort bool
		if !s.callUI(func() {
			if req.Method == "chat.set_effort" && !validEffortValue(params.Value) {
				current, err := s.backend.ChatSettings(params.ChatID)
				if err != nil {
					callErr = err
					return
				}
				if current.Engine != "codex" || !slices.ContainsFunc(current.Efforts, func(choice ChatSettingsChoice) bool {
					return choice.Value == params.Value
				}) {
					unknownEffort = true
					return
				}
			}
			if err := setter(params.ChatID, params.Value); err != nil {
				callErr = err
				return
			}
			settings, callErr = s.backend.ChatSettings(params.ChatID)
		}) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if unknownEffort {
			c.respondError(req.ID, "bad_request", "unknown effort")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, settings)

	case "chat.new":
		var params struct {
			ProjectID string           `json:"project_id"`
			ChatID    string           `json:"chat_id"`
			Title     string           `json:"title"`
			AutoTitle *bool            `json:"auto_title"`
			Settings  *NewChatSettings `json:"settings"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return
		}
		params.ChatID = strings.ToLower(strings.TrimSpace(params.ChatID))
		if params.ChatID != "" && !validClientChatID(params.ChatID) {
			c.respondError(req.ID, "bad_request", "invalid chat_id")
			return
		}
		if settings := params.Settings; settings != nil {
			if settings.Engine != nil {
				value := strings.ToLower(strings.TrimSpace(*settings.Engine))
				if value != "" && !validEngineValue(value) {
					c.respondError(req.ID, "bad_request", "unknown engine")
					return
				}
			}
			if settings.Mode != nil {
				value := strings.TrimSpace(*settings.Mode)
				if value != "" && !validPermissionModeValue(value) {
					c.respondError(req.ID, "bad_request", "unknown permission mode")
					return
				}
			}
		}
		var chatID string
		var callErr error
		if creator, ok := s.backend.(ClientChatCreator); ok {
			if !s.callUI(func() {
				chatID, callErr = creator.CreateChat(NewChatParams{
					ProjectID: params.ProjectID,
					ChatID:    params.ChatID,
					Title:     params.Title,
					AutoTitle: params.AutoTitle,
					Settings:  params.Settings,
				})
			}) {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
		} else {
			if !s.callUI(func() { chatID, callErr = s.backend.NewChat(params.ProjectID) }) {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{"chat_id": chatID})

	case "approval.resolve":
		var params struct {
			ChatID       string `json:"chat_id"`
			PermissionID int    `json:"permission_id"`
			Allow        bool   `json:"allow"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		var callErr error
		if !s.callUI(func() {
			callErr = s.backend.ResolveApproval(params.ChatID, params.PermissionID, params.Allow)
		}) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.answer_question":
		var params struct {
			ChatID       string            `json:"chat_id"`
			PermissionID int               `json:"permission_id"`
			Answers      map[string]string `json:"answers"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		if len(params.Answers) == 0 {
			c.respondError(req.ID, "bad_request", "answers required")
			return
		}
		var callErr error
		if !s.callUI(func() {
			callErr = s.backend.AnswerQuestion(params.ChatID, params.PermissionID, params.Answers)
		}) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "run.interrupt":
		var params struct {
			RunID string `json:"run_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.RunID == "" {
			c.respondError(req.ID, "bad_request", "run_id required")
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = s.backend.Interrupt(params.RunID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "terminal.keys":
		var params struct {
			RunID string   `json:"run_id"`
			Keys  []string `json:"keys"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.RunID == "" {
			c.respondError(req.ID, "bad_request", "run_id required")
			return
		}
		if !validRunKeys(params.Keys) {
			c.respondError(req.ID, "bad_request", "keys must be named terminal keys")
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = s.backend.SendRunKeys(params.RunID, params.Keys) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "terminal.watch":
		var params struct {
			RunID string `json:"run_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.RunID == "" {
			c.respondError(req.ID, "bad_request", "run_id required")
			return
		}
		var text TerminalText
		var callErr error
		if !s.callUI(func() {
			found := false
			for _, run := range s.backend.Snapshot().Runs {
				if run.ID == params.RunID {
					found = true
					break
				}
			}
			if !found {
				callErr = ErrUnknownRun
				return
			}
			s.backend.RequestTerminal(params.RunID)
			text, _ = s.backend.Terminal(params.RunID)
			if text.Address == "" {
				callErr = ErrNotReady
			}
		}) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.setRun(params.RunID, time.Now())
		c.respond(req.ID, map[string]any{"address": text.Address})

	case "terminal.unwatch":
		c.clearRun()
		c.respond(req.ID, map[string]any{})

	case "terminal.attach", "shell.attach":
		// One attachment family, two wire names: a shell.attach is the personal
		// shell's screen, a terminal.attach is one run's. They keep separate
		// method names so an older host answers the one it does not know with
		// unsupported rather than misreading it.
		runID, params, ok := c.terminalAttachParams(req)
		if !ok {
			return
		}
		sessions, ok := TerminalSessions(s.backend)
		if !ok || !sessions.Serves(runID) {
			c.respondError(req.ID, "unsupported", terminalUnsupported(runID))
			return
		}
		attach := func() (ShellAttachResult, error) {
			return sessions.Attach(c.id, runID, params.Cols, params.Rows)
		}
		if terminalAttachRunsOffUI(runID) {
			// The host opens an hc stream here, so the read loop keeps serving
			// the connection while the attach is on its way.
			go func() {
				result, err := attach()
				if err != nil {
					c.respondError(req.ID, errorCode(err), err.Error())
					return
				}
				c.respondTerminalAttach(req.ID, runID, result)
			}()
			return
		}
		// The personal shell's attach only touches UI-thread state, so it runs
		// there and answers before any frame is read.
		var result ShellAttachResult
		var callErr error
		if !s.callUI(func() { result, callErr = attach() }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respondTerminalAttach(req.ID, runID, result)

	case "terminal.raw", "shell.raw":
		var params struct {
			RunID string `json:"run_id"`
			Data  []byte `json:"data"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return
		}
		runID, ok := c.terminalRunID(req, params.RunID)
		if !ok {
			return
		}
		if len(params.Data) == 0 {
			c.respondError(req.ID, "bad_request", "malformed params")
			return
		}
		if len(params.Data) > MaxShellRawBytes {
			c.respondError(req.ID, "bad_request", fmt.Sprintf("data exceeds %d KiB", MaxShellRawBytes>>10))
			return
		}
		sessions, ok := TerminalSessions(s.backend)
		if !ok || !sessions.Serves(runID) {
			c.respondError(req.ID, "unsupported", terminalUnsupported(runID))
			return
		}
		data := params.Data
		var callErr error
		if !s.callUI(func() { callErr = sessions.Raw(c.id, runID, data) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "terminal.resize", "shell.resize":
		var params struct {
			RunID string `json:"run_id"`
			Cols  int    `json:"cols"`
			Rows  int    `json:"rows"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return
		}
		runID, ok := c.terminalRunID(req, params.RunID)
		if !ok {
			return
		}
		if params.Cols <= 0 || params.Rows <= 0 || params.Cols > MaxShellCols || params.Rows > MaxShellRows {
			c.respondError(req.ID, "bad_request", "cols and rows must be a terminal size")
			return
		}
		sessions, ok := TerminalSessions(s.backend)
		if !ok || !sessions.Serves(runID) {
			c.respondError(req.ID, "unsupported", terminalUnsupported(runID))
			return
		}
		cols, rows := params.Cols, params.Rows
		var callErr error
		if !s.callUI(func() { callErr = sessions.Resize(c.id, runID, cols, rows) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "terminal.detach", "shell.detach":
		var params struct {
			RunID string `json:"run_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return
		}
		runID, ok := c.terminalRunID(req, params.RunID)
		if !ok {
			return
		}
		sessions, ok := TerminalSessions(s.backend)
		if !ok || !sessions.Serves(runID) {
			c.respondError(req.ID, "unsupported", terminalUnsupported(runID))
			return
		}
		// The screen is freed through the UI thread before the reply, so an
		// attach that follows the detach starts from a fresh mirror instead of
		// racing the one it replaces.
		c.clearTerminalAttach(runID)
		if !s.callUI(func() { sessions.Detach(c.id, runID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		c.respond(req.ID, map[string]any{})

	case "shell.status":
		var status ShellStatusResult
		if !s.callUI(func() { status = s.backend.ShellState() }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		c.respond(req.ID, status)

	case "shell.start", "shell.restart":
		var status ShellStatusResult
		var callErr error
		if !s.callUI(func() {
			if req.Method == "shell.start" {
				callErr = s.backend.ShellStart()
			} else {
				callErr = s.backend.ShellRestart()
			}
			if callErr == nil {
				status = s.backend.ShellState()
			}
		}) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, status)

	case "shell.watch":
		var shell ShellTextResult
		if !s.callUI(func() { shell = s.backend.ShellText() }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		c.setShellWatch(shell)
		c.respond(req.ID, shell)

	case "shell.unwatch":
		c.clearShellWatch()
		c.respond(req.ID, map[string]any{})

	case "shell.input":
		var params struct {
			Text  string `json:"text"`
			Enter bool   `json:"enter"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return
		}
		if len(params.Text) > MaxShellInputBytes {
			c.respondError(req.ID, "bad_request", fmt.Sprintf("text exceeds %d KiB", MaxShellInputBytes>>10))
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = s.backend.ShellInput(params.Text, params.Enter) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "shell.keys":
		var params struct {
			Keys []string `json:"keys"`
		}
		if err := decodeParams(req.Params, &params); err != nil || !validRunKeys(params.Keys) {
			c.respondError(req.ID, "bad_request", "keys must be named terminal keys")
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = s.backend.ShellKeys(params.Keys) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.image":
		var params struct {
			ChatID string `json:"chat_id"`
			ItemID string `json:"item_id"`
			Index  int    `json:"index"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" ||
			params.ItemID == "" || params.Index < 0 {
			c.respondError(req.ID, "bad_request", "chat_id, item_id and index required")
			return
		}
		// A file read and a possible re-encode can take a moment. The
		// goroutine keeps the read loop answering chat requests, exactly
		// like the Git reads; sendMu still serializes the response.
		go func() {
			result, err := s.backend.ChatImage(params.ChatID, params.ItemID, params.Index)
			if err != nil {
				c.respondError(req.ID, errorCode(err), err.Error())
				return
			}
			// The backend owns the legacy inline 720 KiB budget; this second
			// guard keeps one misbehaving implementation from producing a
			// frame Seal would silently drop.
			if len(result.Data) > MaxChatImageBytes {
				c.respondError(req.ID, errorCode(ErrUnsupported), "image exceeds the frame budget")
				return
			}
			raw, err := json.Marshal(response{ID: req.ID, OK: true, Result: result})
			if err != nil || len(raw)+aeadTagSize > MaxFrameSize {
				c.respondError(req.ID, errorCode(ErrUnsupported), "image response exceeds one frame")
				return
			}
			c.send(raw)
		}()

	case "chat.file":
		var params struct {
			ChatID string `json:"chat_id"`
			Path   string `json:"path"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" ||
			strings.TrimSpace(params.Path) == "" {
			c.respondError(req.ID, "bad_request", "chat_id and path required")
			return
		}
		fileBackend, ok := s.backend.(ChatFileBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat.file is unavailable")
			return
		}
		go func() {
			result, err := fileBackend.ChatFile(params.ChatID, params.Path)
			if err != nil {
				c.respondError(req.ID, errorCode(err), err.Error())
				return
			}
			result = clampChatFileResult(result)
			raw, err := json.Marshal(response{ID: req.ID, OK: true, Result: result})
			if err != nil || len(raw)+aeadTagSize > MaxFrameSize {
				c.respondError(req.ID, errorCode(ErrUnsupported), "file response exceeds one frame")
				return
			}
			c.send(raw)
		}()

	case "blob.check":
		var params struct {
			IDs []string `json:"ids"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "ids must be an array")
			return
		}
		if len(params.IDs) > MaxBlobCheckIDs {
			c.respondError(req.ID, "bad_request", fmt.Sprintf("at most %d blob ids", MaxBlobCheckIDs))
			return
		}
		for _, id := range params.IDs {
			if !ValidBlobID(id) {
				c.respondError(req.ID, "bad_request", "invalid blob id")
				return
			}
		}
		var missing []string
		var callErr error
		if !s.callUI(func() { missing, callErr = s.backend.BlobCheck(params.IDs) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, BlobCheckResult{Missing: nonNilStrings(missing)})

	case "blob.put":
		var params struct {
			ID         string `json:"id"`
			TransferID string `json:"transfer_id"`
			Seq        uint64 `json:"seq"`
			Final      bool   `json:"final"`
			Data       []byte `json:"data"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed blob.put params")
			return
		}
		if !ValidBlobID(params.ID) {
			c.respondError(req.ID, "bad_request", "invalid blob id")
			return
		}
		if params.TransferID == "" || len(params.TransferID) > 128 {
			c.respondError(req.ID, "bad_request", "transfer_id required")
			return
		}
		if len(params.Data) == 0 {
			c.respondError(req.ID, "bad_request", "chunk has no data")
			return
		}
		if len(params.Data) > MaxBlobPutChunkBytes {
			c.respondError(req.ID, "bad_request",
				fmt.Sprintf("chunk exceeds %d KiB", MaxBlobPutChunkBytes>>10))
			return
		}
		assembled, err := c.addBlobChunk(params.ID, params.TransferID, params.Seq, params.Final, params.Data)
		if err != nil {
			c.respondError(req.ID, "bad_request", err.Error())
			return
		}
		if !params.Final {
			c.respond(req.ID, BlobPutResult{Received: params.Seq})
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = s.backend.BlobPut(params.ID, assembled) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, BlobPutResult{Received: params.Seq})

	case "blob.get":
		var params struct {
			ID     string `json:"id"`
			Offset int64  `json:"offset"`
			Max    int64  `json:"max"`
		}
		if err := decodeParams(req.Params, &params); err != nil ||
			params.Offset < 0 || params.Max < 0 {
			c.respondError(req.ID, "bad_request", "id, offset and max required")
			return
		}
		if !ValidBlobID(params.ID) {
			c.respondError(req.ID, "bad_request", "invalid blob id")
			return
		}
		max := params.Max
		if max <= 0 || max > MaxBlobGetBytes {
			max = MaxBlobGetBytes
		}
		var page BlobGetResult
		var callErr error
		if !s.callUI(func() { page, callErr = s.backend.BlobGet(params.ID, params.Offset, int(max)) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		// Stateless offset paging: the backend clamps to MaxBlobGetBytes, and
		// this second guard keeps a misbehaving page from exceeding one frame.
		if len(page.Data) > MaxBlobGetBytes {
			c.respondError(req.ID, errorCode(ErrUnsupported), "blob page exceeds the frame budget")
			return
		}
		c.respond(req.ID, page)

	case "sync":
		// One batch of sync protocol frames. The device id comes from the
		// authenticated connection, never from the body: a paired phone may
		// only sync as itself. The batch runs on the UI thread like the other
		// backend calls; the app keeps one engine per device and serializes
		// Handle (Engine is not goroutine-safe).
		var params struct {
			Messages     []localsync.Message `json:"messages"`
			MessagesZstd []byte              `json:"messages_zstd"`
			AcceptZstd   bool                `json:"accept_zstd"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "messages must be an array of sync messages")
			return
		}
		if len(params.MessagesZstd) > 0 {
			decoded, err := DecodeSyncMessagesZstd(params.MessagesZstd)
			if err != nil {
				c.respondError(req.ID, "bad_request", err.Error())
				return
			}
			params.Messages = decoded
		}
		deviceID := c.authenticatedDeviceID()
		if deviceID == "" {
			c.respondError(req.ID, "not_ready", "connection is not authenticated")
			return
		}
		// An explicit empty array drains the next page of the previous reply
		// without calling the backend; with nothing queued it is a no-op. A
		// request with no messages field keeps the old empty-batch behavior
		// (a backend call), so a legacy client is never silently skipped.
		if len(params.MessagesZstd) == 0 && params.Messages != nil && len(params.Messages) == 0 {
			result := c.drainSyncPage(params.AcceptZstd)
			result.SyncEpoch = s.syncEpoch
			c.respond(req.ID, result)
			return
		}
		if c.syncReplyPending() {
			c.respondError(req.ID, "bad_request", "drain the previous sync reply first")
			return
		}
		// A same-user Unix socket and an explicitly trusted host-to-host link
		// may relay other devices' ops; every other paired connection may only
		// push ops authored by the document device it announces in sync.hello.
		trusted := c.local || (s.cfg.TrustedDevice != nil && s.cfg.TrustedDevice(deviceID))
		policy := localsync.Policy{
			Epoch:       s.syncEpoch,
			Trusted:     trusted,
			BindAuthors: !trusted,
		}
		var out []localsync.Message
		var ok bool
		var callErr error
		if concurrent, isConcurrent := s.backend.(ConcurrentSyncBackend); isConcurrent {
			const slow = 250 * time.Millisecond
			ok = true
			start := time.Now()
			out, callErr = concurrent.SyncWithPolicy(deviceID, policy, params.Messages)
			elapsed := time.Since(start)
			if elapsed >= slow || callErr != nil {
				code := "ok"
				if callErr != nil {
					code = errorCode(callErr)
				}
				s.logf("rpc method=%s client=%s id=%d conn=%s messages=%d params_bytes=%d status=completed code=%s ui_queue_ms=0 ui_exec_ms=%d",
					req.Method, syncTrace(req.Trace), req.ID, c.id, len(params.Messages), len(req.Params), code, elapsed.Milliseconds())
			}
		} else {
			ok, callErr = c.callSyncUI(req, len(params.Messages), func() error {
				if policyBackend, ok := s.backend.(SyncPolicyBackend); ok {
					policyBackend.SetSyncPolicy(deviceID, policy)
				}
				var err error
				out, err = s.backend.Sync(deviceID, params.Messages)
				return err
			})
		}
		if !ok {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		// Remember the document device id this client authors rows with, so
		// blob.wanted can reach the author rather than every connection.
		for _, msg := range params.Messages {
			if msg.Type != localsync.TypeHello {
				continue
			}
			var hello localsync.Hello
			if err := msg.Decode(&hello); err != nil || hello.DeviceID == "" {
				continue
			}
			c.mu.Lock()
			c.docDeviceID = hello.DeviceID
			c.mu.Unlock()
		}
		result, err := c.queueSyncReply(out, params.AcceptZstd)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		result.SyncEpoch = s.syncEpoch
		c.respond(req.ID, result)

	case "bot.board":
		backend, ok := s.backend.(BotBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host does not serve the project bot")
			return
		}
		projectID, ok := c.botProjectParam(req)
		if !ok {
			return
		}
		var result BotBoardResult
		var callErr error
		if !s.callUI(func() { result, callErr = backend.BotBoard(projectID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, normalizeBotBoard(result))

	case "bot.goals":
		backend, ok := s.backend.(BotBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host does not serve the project bot")
			return
		}
		projectID, ok := c.botProjectParam(req)
		if !ok {
			return
		}
		var result BotGoalsResult
		var callErr error
		if !s.callUI(func() { result, callErr = backend.BotGoals(projectID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, clampBotGoals(result))

	case "bot.memory":
		backend, ok := s.backend.(BotBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host does not serve the project bot")
			return
		}
		projectID, ok := c.botProjectParam(req)
		if !ok {
			return
		}
		var result BotMemoryResult
		var callErr error
		if !s.callUI(func() { result, callErr = backend.BotMemory(projectID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, clampBotMemory(result))

	case "bot.memory.save", "bot.memory.delete":
		backend, ok := s.backend.(BotMemoryEditor)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host cannot edit bot memory")
			return
		}
		var edit BotMemoryEdit
		deleting := req.Method == "bot.memory.delete"
		if err := decodeParams(req.Params, &edit); err != nil || strings.TrimSpace(edit.HomeID) == "" || strings.TrimSpace(edit.BotID) == "" || (deleting && strings.TrimSpace(edit.ID) == "") || (!deleting && (strings.TrimSpace(edit.Body) == "" || len(edit.Body) > BotBodyMaxBytes)) {
			c.respondError(req.ID, "bad_request", "invalid bot memory edit")
			return
		}
		var result BotMemorySaved
		var callErr error
		if !s.callUI(func() { result, callErr = backend.EditBotMemory(edit, deleting) }) {
			c.respondError(req.ID, "not_ready", "host is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, result)

	case "bot.rename":
		backend, ok := s.backend.(BotRenamer)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host cannot rename the project bot")
			return
		}
		chatID, name, ok := c.botRenameParam(req)
		if !ok {
			return
		}
		var result BotRenameResult
		var callErr error
		if !s.callUI(func() { result, callErr = backend.RenameBot(chatID, name) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, result)

	case "bot.create":
		backend, ok := s.backend.(BotCreator)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host cannot create project bots")
			return
		}
		projectID, name, instructions, model, ok := c.botCreateParam(req)
		if !ok {
			return
		}
		var result BotCreateResult
		var callErr error
		if !s.callUI(func() { result, callErr = backend.CreateProjectBot(projectID, name, instructions, model) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, result)

	case "bot.owner":
		backend, ok := s.backend.(BotOwnerSetter)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host cannot assign bots")
			return
		}
		projectID, homeID, botID, ok := c.botOwnerParam(req)
		if !ok {
			return
		}
		var result BotOwnerResult
		var callErr error
		if !s.callUI(func() { result, callErr = backend.SetBotOwner(projectID, homeID, botID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, result)

	case "bot.delete":
		backend, ok := s.backend.(BotDeleter)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host cannot delete bots")
			return
		}
		homeID, botID, ok := c.botDeleteParam(req)
		if !ok {
			return
		}
		var result BotDeleteResult
		var callErr error
		if !s.callUI(func() { result, callErr = backend.DeleteBot(homeID, botID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, result)

	case "preview.open":
		var params PreviewOpenParams
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return
		}
		result, err := s.openPreviewProxy(params.Host, params.Port, c.remoteAddr)
		if err != nil {
			c.respondError(req.ID, previewErrorCode(err), err.Error())
			return
		}
		s.logf("conn %s ip=%s: preview.open target=%s:%d url=%s tailscale=%v", c.id, c.remoteAddr, params.Host, params.Port, result.URL, result.Tailscale)
		c.respond(req.ID, result)

	case "ping":
		c.respond(req.ID, map[string]any{"server_ms": time.Now().UnixMilli()})

	default:
		c.respondError(req.ID, "bad_request", "unknown method")
	}
}

func (s *Server) openPreviewProxy(host string, port int, clientAddr string) (PreviewOpenResult, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return PreviewOpenResult{}, errors.New("remote: server closed")
	}
	if s.previewProxies == nil {
		s.previewProxies = newPreviewProxyManager()
	}
	mgr := s.previewProxies
	bindOverride := s.previewBindIP
	s.mu.Unlock()
	return mgr.open(context.Background(), host, port, bindOverride, previewClientIP(clientAddr))
}

func previewClientIP(remoteAddr string) net.IP {
	trimmed := strings.TrimSpace(remoteAddr)
	if trimmed == "" {
		return nil
	}
	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		trimmed = host
	}
	ip := net.ParseIP(strings.Trim(trimmed, "[]"))
	if ip4 := ip.To4(); ip4 != nil {
		return ip4
	}
	return ip
}

func previewErrorCode(err error) string {
	switch {
	case errors.Is(err, errPreviewBadTarget):
		return "bad_request"
	case errors.Is(err, errPreviewNoAddress):
		return "no_preview_address"
	case errors.Is(err, errPreviewTargetUnavailable):
		return "target_unavailable"
	default:
		return "internal"
	}
}

// botProjectParam decodes the project_id every bot request needs. An empty id
// answers bad_request and reports false, so the three bot cases share one rule
// and a missing field never reaches the backend.
func (c *conn) botProjectParam(req request) (string, bool) {
	var params struct {
		ProjectID string `json:"project_id"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return "", false
	}
	projectID := strings.TrimSpace(params.ProjectID)
	if projectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return "", false
	}
	return projectID, true
}

// botRenameParam decodes bot.rename's chat_id and name. An empty chat id is
// bad_request and reports false. An empty name is deliberately allowed through:
// the backend knows whether the chat is the bot chat and gives the precise
// reason (invalid_bot_rename), which one generic message here could not.
func (c *conn) botCreateParam(req request) (projectID, name, instructions, model string, ok bool) {
	var params struct {
		ProjectID    string `json:"project_id"`
		Name         string `json:"name"`
		Instructions string `json:"instructions"`
		Model        string `json:"model"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return "", "", "", "", false
	}
	projectID = strings.TrimSpace(params.ProjectID)
	return projectID, params.Name, params.Instructions, params.Model, true
}

// botOwnerParam decodes bot.owner's ids. An empty project id is bad_request;
// empty home and bot ids together are the clear operation.
func (c *conn) botOwnerParam(req request) (projectID, homeID, botID string, ok bool) {
	var params struct {
		ProjectID string `json:"project_id"`
		HomeID    string `json:"home_id"`
		BotID     string `json:"bot_id"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return "", "", "", false
	}
	projectID = strings.TrimSpace(params.ProjectID)
	if projectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return "", "", "", false
	}
	return projectID, strings.TrimSpace(params.HomeID), strings.TrimSpace(params.BotID), true
}

func (c *conn) botDeleteParam(req request) (homeID, botID string, ok bool) {
	var params struct {
		HomeID string `json:"home_id"`
		BotID  string `json:"bot_id"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return "", "", false
	}
	homeID = strings.TrimSpace(params.HomeID)
	if homeID == "" {
		c.respondError(req.ID, "bad_request", "home_id required")
		return "", "", false
	}
	return homeID, strings.TrimSpace(params.BotID), true
}

func (c *conn) botRenameParam(req request) (chatID, name string, ok bool) {
	var params struct {
		ChatID string `json:"chat_id"`
		Name   string `json:"name"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return "", "", false
	}
	chatID = strings.TrimSpace(params.ChatID)
	if chatID == "" {
		c.respondError(req.ID, "bad_request", "chat_id required")
		return "", "", false
	}
	return chatID, params.Name, true
}

func decodeParams(raw json.RawMessage, v any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return json.Unmarshal(raw, v)
}

func randomToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// readHandshakeLine reads a newline-terminated line without reading past it,
// so the same stream can then carry binary frames.
func readHandshakeLine(r io.Reader, max int) ([]byte, error) {
	line := make([]byte, 0, 256)
	var b [1]byte
	for {
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return nil, err
		}
		if b[0] == '\n' {
			if len(line) == 0 {
				return nil, errors.New("remote: empty handshake line")
			}
			return line, nil
		}
		line = append(line, b[0])
		if len(line) > max {
			return nil, errors.New("remote: handshake line too long")
		}
	}
}

// readWireFrame reads one length-prefixed frame, enforcing the 1 MiB limit
// before allocating the body.
func readWireFrame(r io.Reader) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	size := binary.LittleEndian.Uint32(header[:])
	if size > MaxFrameSize {
		return nil, ErrFrameTooLarge
	}
	frame := make([]byte, frameHeaderSize+int(size))
	copy(frame, header[:])
	if _, err := io.ReadFull(r, frame[frameHeaderSize:]); err != nil {
		return nil, err
	}
	return frame, nil
}
