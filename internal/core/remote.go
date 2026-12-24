package core

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"jijm/internal/localsync"
	"jijm/internal/model"
)

// PairedClient is one authenticated connection to a paired host: the
// surface hostcore's sync sessions consume. *remote.Client implements
// it; transports hand it out.
type PairedClient interface {
	Call(ctx context.Context, method string, params, result any) error
	Close() error
	Done() <-chan struct{}
	Events() <-chan model.RemoteEvent
	Hello() (model.ServerHello, bool)
	Err() error
}

// PublishBatch is the opaque handle hostcore's publish pump passes
// between collection and flush. The concrete batch lives in
// internal/remote; only the server collects and flushes it.
type PublishBatch interface{}

// Backend is implemented by the desktop App. Except for the Git and Files
// reads and ChatImage, its methods run on the UI thread and must only read
// in-memory state or start asynchronous work. GitStatus, GitDiff and a
// GitCommitBackend's GitCommit block for up to ~45s; FilesList and FilesRead
// read the host's disk; ChatImage reads a file and may re-encode it. All of
// them must be called from a background goroutine; their implementations
// post the chat or project lookup to the UI thread themselves.
type Backend interface {
	Snapshot() model.RemoteSnapshot
	Chat(chatID string) (model.ChatSnapshot, error)
	ChatSettings(chatID string) (model.ChatSettings, error)
	SetChatModel(chatID, value string) error
	SetChatEffort(chatID, value string) error
	SetChatPermission(chatID, value string) error
	SetChatEngine(chatID, value string) error
	SubscribeChat(chatID string) error
	Send(chatID, text, itemID string, images []model.ChatImageUpload, attachments []model.ChatAttachmentUpload) error
	NewChat(projectID string) (string, error)
	ResolveApproval(chatID string, permissionID int, allow bool) error
	AnswerQuestion(chatID string, permissionID int, answers map[string]string) error
	Interrupt(runID string) error
	// InterruptChat interrupts the current turn of one chat's own sidecar,
	// leaving its workers alive. It is the remote equivalent of the
	// desktop's stop control; Interrupt only interrupts a worker run.
	InterruptChat(chatID string) error
	SendRunKeys(runID string, keys []string) error
	Terminal(runID string) (model.TerminalText, bool)
	RequestTerminal(runID string)
	ChatImage(chatID, itemID string, index int) (model.ChatImageResult, error)
	// The personal shell methods project the "open shell" drawer: its state,
	// its plain-text screen, and writes to the same pty a desktop keystroke
	// reaches. They are not an ANSI/attach terminal.
	ShellState() model.ShellStatusResult
	ShellStart() error
	ShellRestart() error
	ShellText() model.ShellTextResult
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
	BlobGet(id string, offset int64, max int) (model.BlobGetResult, error)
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
	BotBoard(projectID string, botID ...string) (model.BotBoardResult, error)
	BotGoals(projectID string, botID ...string) (model.BotGoalsResult, error)
	BotMemory(projectID string, botID ...string) (model.BotMemoryResult, error)
}

// ChatAgentStatusBackend is implemented by a Backend that projects native
// engine status (loops, todos, subagents) for open chats. Runs on the UI thread.
type ChatAgentStatusBackend interface {
	ChatAgentStatusSnapshot(chatID string) (model.ChatAgentStatus, error)
}

// ChatBtwBackend is implemented by a Backend that serves ephemeral /btw
// side-query sessions for open chats. All methods run on the UI thread.
type ChatBtwBackend interface {
	ChatBtwSnapshot(chatID string) (model.ChatBtwState, error)
	SendChatBtw(chatID, text string) error
	InterruptChatBtw(chatID string) error
	CloseChatBtw(chatID string) error
}

// ChatCommandsBackend is implemented by a Backend that can project and
// refresh one chat's slash-command discovery. It is optional: an older or
// minimal backend answers chat.commands with unsupported, and a lockstep
// client shows that reason instead of probing.
//
// Both methods are called on the UI thread: ChatCommandsSnapshot through
// callUI on Publish's every tick and RefreshChatCommands once per request.
// model.RemoteSnapshot must therefore be cheap and read-only; it only reads in-memory
// discovery state, exactly like ChatSettings. Refresh is allowed to start
// asynchronous work (the sidecar that answers with a commands frame) and
// returns as soon as it has asked; the server polls model.RemoteSnapshot for the answer.
// A chat the host does not know answers ErrUnknownChat.
type ChatCommandsBackend interface {
	// ChatCommandsSnapshot is one chat's current discovery state: the loaded
	// list, the last good cache, the readable error and the revision of the
	// attempt it describes.
	ChatCommandsSnapshot(chatID string) (model.ChatCommandsResult, error)
	// RefreshChatCommands asks the host to rediscover the chat's commands.
	// It is a no-op while an attempt is already in flight.
	RefreshChatCommands(chatID string) error
}

// ChatFileBackend is optionally implemented by a Backend to resolve and read
// file, directory, or image references from a chat message.
type ChatFileBackend interface {
	ChatFile(chatID, refPath string) (model.ChatFileResult, error)
}

// ChatPresentationBackend is optionally implemented by a Backend that owns the
// fields a chat row shows. chat.presentation carries a phone's archive and
// rename requests, and the backend keeps the one policy the desktop applies,
// so a refused archive answers with the host's own reason instead of the
// client's guess at one.
type ChatPresentationBackend interface {
	UpdateChatPresentation(chatID string, want model.ChatPresentation) error
}

// ChatDocDeleteBackend is optionally implemented by a Backend that owns the
// document store. chat.doc_delete carries any client's request to delete a
// chat: DeleteChatDoc writes the chat.delete tombstone operation into the
// workspace document and it enters the sync log, which is the source of
// deletion propagation to every other device. It is idempotent: an unknown
// or already-deleted chat is a successful no-op.
type ChatDocDeleteBackend interface {
	DeleteChatDoc(chatID string) error
}

// ChatDocBackend is optionally implemented by a Backend that owns the
// local document store. It is the local document channel behind the
// docs.* and chat.doc_* / project.doc_* RPCs: a client that has no live
// projection on this host reads and writes the host's own documents
// (the chats and projects lists and one chat's items) directly, instead
// of going through the sync protocol.
//
// The backend only reads and writes the local document store; it never
// moves a projection version or cursor. DocService is goroutine-safe
// and its calls may block on disk IO, so implementations run off the
// UI thread (the server calls them on the connection goroutine, never
// through callUI).
type ChatDocBackend interface {
	DocGet(name string) (json.RawMessage, uint64, error)
	DocSetRaw(name string, value json.RawMessage, version uint64) (uint64, error)
	AppendChatDocItem(chatID string, item ChatItem) (string, error)
	SetChatDocItemText(chatID, itemID, text string) error
	SetChatDocItemFields(chatID, itemID string, fields map[string]any) error
	RetryChatDocItem(chatID, itemID string) (int, error)
	CreateChatRow(chat Chat) error
	UpsertProject(project Project) error
	RebindChatHost(chatID, hostID string) error
	RebindProjectHost(projectID, hostID string) ([]string, error)
	ChatDocMeta(chatID string) (Chat, bool)
	ChatDocList() []Chat
	ProjectDocList() []Project
	ChatDocHostBinding(projectID string) (string, string)
	ProjectDocHostBinding(projectID string) string
	ProjectDocDeleted(projectID string) bool
	HostDocName(hostID string) string
	ChatDocTitle(chatID string) (string, bool)
}

// ChatMirrorBackend is optionally implemented by a Backend that can serve a
// read-only full-history mirror of one chat (chat.mirror) to a client that
// is away from the live projection: the document store still holds every
// synced item even when no live session for the chat is open on the host.
// A backend that does not implement it answers chat.mirror with unsupported.
//
// FullChatItems is read-only and runs off the UI thread on the connection
// goroutine: it reads the full document with no live-window limit (unlike
// the last-200 projection chat.open serves), calls no UI-thread state and
// moves no projection version or cursor. Callers clamp offset/limit before
// calling (limit <= 0 means 50, limit > 200 is truncated to 200, a negative
// offset means 0); implementations clamp defensively as well and, on
// success, return a non-nil slice, the full item count as total, and the
// requested page. An unknown or deleted chat answers
// model.ErrRemoteUnknownChat; a host whose document store is not ready
// answers model.ErrNotReady.
type ChatMirrorBackend interface {
	FullChatItems(chatID string, offset, limit int) ([]model.ChatItem, int, error)
}

// ChatReadBackend is optionally implemented by a Backend that owns per-chat
// unread state across connected clients. Calling MarkChatRead clears the
// chat's unread bit on the host so every connected client turns gray together.
type ChatReadBackend interface {
	MarkChatRead(chatID string) error
}

type ChatRestartBackend interface {
	RestartChat(chatID string) error
}

type ChatVersionBackend interface {
	ChatVersion(chatID string) uint64
}

// ClientConfig configures a desktop-side client connection to a remote jijm
// host. The fields mirror the pairing link: Addrs are the transport addresses
// (host:port), CertFingerprint is the lowercase hex SHA-256 digest the pairing
// carries, and DeviceID/PSK name the paired device.
type ClientConfig struct {
	// Addrs are the candidate host:port addresses, tried in order until one
	// completes both the QUIC and the PSK handshake.
	Addrs []string
	// CertFingerprint pins the host certificate. It uses the same lowercase
	// hex SHA-256 form as Pairing.CertFingerprint.
	CertFingerprint string
	// DeviceID and DeviceName identify this client to the host.
	DeviceID   string
	DeviceName string
	// PSK is the 32-byte pairing secret.
	PSK []byte
	// Local marks a same-user Unix socket connection. A local client has no
	// certificate and no PSK: the host authenticates the socket's peer uid.
	// Addrs names the socket path.
	Local bool
	// ConnectTimeout bounds one candidate's QUIC dial. Zero uses 5s.
	ConnectTimeout time.Duration
	// HandshakeTimeout bounds writing hello and reading welcome. Zero uses 5s.
	HandshakeTimeout time.Duration
	// RequestTimeout bounds one Call from seal to response. Zero uses 10s.
	RequestTimeout time.Duration
	// Dialer opens one candidate address. Nil dials QUIC directly with TLS
	// pinned to CertFingerprint; tests inject a stream instead.
	Dialer Dialer
}

// ConcurrentSyncBackend is an optional capability for thread-safe document
// sync backends that manage their own locking and can run off the UI thread.
type ConcurrentSyncBackend interface {
	SyncWithPolicy(deviceID string, policy localsync.Policy, messages []localsync.Message) ([]localsync.Message, error)
}

// Config configures the mobile listener.
type RemoteConfig struct {
	// Addr overrides the listen address (host:port). When empty the server
	// listens on all interfaces at Port.
	Addr    string
	Port    int
	ALPN    string
	CertPEM []byte
	KeyPEM  []byte
	Devices []model.Device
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

// Dialer opens the byte stream for one candidate address. The fingerprint is
// the pairing's certificate digest, already lowercased. The returned stream
// carries the handshake and frame protocol; Close must tear down the whole
// transport, not only one direction.
type Dialer func(ctx context.Context, addr, fingerprint string) (StreamConn, error)

// HostBackend is implemented by a Backend that serves the host interface: the
// desktop app, the jijm-host process and test fixtures register a HostPort.
// When a backend implements it, the Git, Files and GitHub methods below run
// through one table and there is no per-feature server logic.
type HostBackend interface {
	Host() HostPort
}

type LocalMobileBackend interface {
	LocalMobile(model.LocalMobileRequest) model.LocalMobileResult
}

// ProjectCommandsBackend is implemented by a Backend that can project and
// refresh slash-command discovery scoped by (projectID, engine) when a chat
// does not yet exist on the host or has no chat-specific session.
type ProjectCommandsBackend interface {
	ProjectCommandsSnapshot(projectID, engine string) (model.ChatCommandsResult, error)
	RefreshProjectCommands(projectID, engine string) error
}

// RelayConfig names one user-deployed Cloudflare Relay. URL is the worker
// base (https://<name>.workers.dev); Room is the 32-hex room id; HostKey is
// the bearer that proves the host to the Durable Object.
type RelayConfig struct {
	URL     string
	Room    string
	HostKey string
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
	RunTerminalAttach(id, runID string, cols, rows int) (model.ShellAttachResult, error)
	RunTerminalFrame(id, runID string) (model.ShellFrame, bool)
	RunTerminalRaw(id, runID string, data []byte) error
	RunTerminalResize(id, runID string, cols, rows int) error
	RunTerminalDetach(id, runID string)
}

// SSHResourcesBackend is an optional Backend interface implemented by hosts
// that manage project-scoped SSH resources (ssh-logs.json and audit records).
type SSHResourcesBackend interface {
	SSHResourcesConfigPath() string
	OnSSHResourcesChanged(projectID string)
}

// ScreenCastBackend is provided by the Mac GUI process. Capability checks and
// capture run outside the UI thread.
type ScreenCastBackend interface {
	ScreenCastAvailable() bool
	CaptureScreen(context.Context, model.Config, func(context.Context, model.Frame) error) error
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
	ShellAttach(id string, cols, rows int) (model.ShellAttachResult, error)
	ShellFrame(id string) (model.ShellFrame, bool)
	ShellRaw(data []byte) error
	ShellResize(cols, rows int) error
	ShellDetach(id string)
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

// TerminalSessionBackend is the attachment surface the server drives: one
// family keyed by (connection, run). An empty runID is the host's personal
// shell; a non-empty one is that run's terminal. Both families reach a client
// as VT frames, and one connection may stream several of them at once.
//
// The host implements the two underlying interfaces (ShellBackend for the
// personal shell, RunTerminalBackend for a run) because what they do is
// genuinely different: the personal shell mirrors the screen this desktop
// already draws and never opens a second attach, while a run's terminal opens
// an hc attach per client and reports how it ended. TerminalSessions adapts
// those two to this one; the server never needs to know which is which.
type TerminalSessionBackend interface {
	// Attach starts (or starts over) one client's attachment and reports the
	// size the screen is drawn at.
	Attach(connID, runID string, cols, rows int) (model.ShellAttachResult, error)
	// Frame returns what brings that client's screen to what the host shows
	// now, and false when nothing changed. A frame with Closed set ends it.
	Frame(connID, runID string) (model.ShellFrame, bool)
	// Raw writes input bytes to the screen's pty.
	Raw(connID, runID string, data []byte) error
	// Resize asks the host's screen to take a size.
	Resize(connID, runID string, cols, rows int) error
	// Detach frees one attachment once its connection is gone.
	Detach(connID, runID string)
	// Serves reports whether this host streams that family at all.
	Serves(runID string) bool
}

// Transport is one paired host's underlying transport: the thing several
// logical connections (Clients) can ride at once, so a host pays for one
// transport per pairing instead of one per connection.
//
// A Transport never shares protocol state between its Clients. Each OpenClient
// performs its own PSK handshake and owns its own frame codec, request budget
// and event channel; a slow sync session and a 120-second panel read never
// wait on each other. What they share is only where the bytes travel, which is
// what the relay counts.
//
// Close releases the transport for new Clients. Clients already open close
// themselves, or fail when the shared transport drops underneath them.
type Transport interface {
	// OpenClient opens one logical connection using cfg's identity (device id
	// and PSK) and its request budget. The transport decides where the bytes
	// travel; an address or relay candidate already in cfg is honoured.
	OpenClient(ctx context.Context, cfg ClientConfig) (PairedClient, error)
	// Close stops the transport. It is safe to call more than once.
	Close() error
}

type TunnelOpener interface {
	OpenTunnel(ctx context.Context, cfg ClientConfig, host string, port int) (StreamConn, error)
}

// ValidBlobID accepts one blob id: a SHA-256 in lowercase hex. Nothing else
// ever names stored bytes, and anything else could escape the store
// directory.
func ValidBlobID(id string) bool { return IsHexID(id, 64) }

// streamConn is the byte stream serveConn needs, independent of QUIC. The
// QUIC stream and a relay virtual stream both satisfy it.
type StreamConn interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
}

// DialSpec is one paired host as the primitives a dial needs: the
// record-side mirror of remote.PairedHostDial. Composition-root
// adapters convert it to the concrete dial config.
type DialSpec struct {
	Local           bool
	Socket          string
	Addrs           []string
	CertFingerprint string
	DeviceID        string
	DeviceName      string
	PSK             []byte
	Link            string
	RelayURL        string
	Room            string
	DialTimeout     time.Duration
}
