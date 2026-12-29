package core

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"jijm/internal/board"
	"jijm/internal/localsync"
	"jijm/internal/model"
)

type PairedClient interface {
	Call(ctx context.Context, method string, params, result any) error
	Close() error
	Done() <-chan struct{}
	Events() <-chan model.RemoteEvent
	Hello() (model.ServerHello, bool)
	Err() error
}

type PublishBatch interface{}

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

	InterruptChat(chatID string) error
	SendRunKeys(runID string, keys []string) error
	Terminal(runID string) (model.TerminalText, bool)
	RequestTerminal(runID string)
	ChatImage(chatID, itemID string, index int) (model.ChatImageResult, error)

	ShellState() model.ShellStatusResult
	ShellStart() error
	ShellRestart() error
	ShellText() model.ShellTextResult
	ShellInput(text string, enter bool) error
	ShellKeys(keys []string) error

	Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error)

	BlobCheck(ids []string) ([]string, error)

	BlobPut(id string, data []byte) error

	BlobGet(id string, offset int64, max int) (model.BlobGetResult, error)
}

type BotBackend interface {
	BotBoard(projectID string, botID ...string) (model.BotBoardResult, error)
	BotGoals(projectID string, botID ...string) (model.BotGoalsResult, error)
	BotMemory(projectID string, botID ...string) (model.BotMemoryResult, error)
}

type ChatAgentStatusBackend interface {
	ChatAgentStatusSnapshot(chatID string) (model.ChatAgentStatus, error)
}

type ChatBtwBackend interface {
	ChatBtwSnapshot(chatID string) (model.ChatBtwState, error)
	SendChatBtw(chatID, text string) error
	InterruptChatBtw(chatID string) error
	CloseChatBtw(chatID string) error
}

type ChatCommandsBackend interface {
	ChatCommandsSnapshot(chatID string) (model.ChatCommandsResult, error)

	RefreshChatCommands(chatID string) error
}

type ChatFileBackend interface {
	ChatFile(chatID, refPath string) (model.ChatFileResult, error)
}

type ChatDocDeleteBackend interface {
	DeleteChatDoc(chatID string) error
}

type ChatDocBackend interface {
	DocGet(name string) (json.RawMessage, uint64, error)
	AppendChatDocItem(chatID string, item ChatItem) (string, error)
	SetChatDocItemText(chatID, itemID, text string) error
	SetChatDocItemFields(chatID, itemID string, fields map[string]any) error
	RetryChatDocItem(chatID, itemID string) (int, error)
	CreateChatRow(chat Chat) error
	UpdateChatFields(chat Chat) error
	UpsertProject(project Project) error
	RemoveProject(projectID string) error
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
	LoadChatDocItemsPage(chatID string, beforeIndex, limit int) (ChatItemsPage, error)
	SearchChatDocItems(chatID, query string, limit int) ([]ChatInThreadMatch, error)
	ChatDocTurnSummaries(chatID string) ([]ChatTurnSummary, error)
	ChatDocFileChanges(chatID string) ([]ChatFileRef, error)
	LoadChatDocSnapshot(chatID, snapshotID string) ([]byte, bool, error)
}

type ChatReadBackend interface {
	MarkChatRead(chatID string) error
}

type AssetDocBackend interface {
	AssetDocList() []Asset
	UpsertAsset(asset Asset) error
	DeleteAsset(assetID string) error
}

type ChatRestartBackend interface {
	RestartChat(chatID string) error
}

type ChatVersionBackend interface {
	ChatVersion(chatID string) uint64
}

type BoardBackend interface {
	BoardGet(chatID string, sinceRevision uint64) (board.GetResult, error)
	BoardApply(chatID string, actor board.Actor, ops []board.BoardOp) (board.ApplyResult, error)
	BoardRender(chatID, pageID string) (board.RenderResult, error)
	BoardDefaultChatID() (string, error)
}

type ClientConfig struct {
	Addrs []string

	CertFingerprint string

	DeviceID   string
	DeviceName string

	PSK []byte

	Local bool

	ConnectTimeout time.Duration

	HandshakeTimeout time.Duration

	RequestTimeout time.Duration

	Dialer Dialer
}

type ConcurrentSyncBackend interface {
	SyncWithPolicy(deviceID string, policy localsync.Policy, messages []localsync.Message) ([]localsync.Message, error)
}

type RemoteConfig struct {
	Addr    string
	Port    int
	ALPN    string
	CertPEM []byte
	KeyPEM  []byte
	Devices []model.Device

	Hosts func() []string

	SyncEpoch string

	TrustedDevice func(deviceID string) bool

	Version string

	HostAPI int

	Domains uint32

	RelayURL string
	Room     string

	WorkspaceID string
	HostID      string
	HostKind    string

	Logf              func(format string, args ...any)
	OnPublishInterest func()
	OnDeviceSeen      func()
}

type Dialer func(ctx context.Context, addr, fingerprint string) (StreamConn, error)

type HostBackend interface {
	Host() HostPort
}

type LocalMobileBackend interface {
	LocalMobile(model.LocalMobileRequest) model.LocalMobileResult
}

// EngineEnvBackend is optional: hosts that manage engine credentials for
// paired clients implement it; others report unsupported. It is separate
// from Backend so existing backends keep compiling.
type EngineEnvBackend interface {
	EngineEnv(model.EngineEnvRequest) model.EngineEnvResult
}

type ProjectCommandsBackend interface {
	ProjectCommandsSnapshot(projectID, engine string) (model.ChatCommandsResult, error)
	RefreshProjectCommands(projectID, engine string) error
}

type RelayConfig struct {
	URL     string
	Room    string
	HostKey string
}

type RunTerminalBackend interface {
	RunTerminalAttach(id, runID string, cols, rows int) (model.ShellAttachResult, error)
	RunTerminalFrame(id, runID string) (model.ShellFrame, bool)
	RunTerminalRaw(id, runID string, data []byte) error
	RunTerminalResize(id, runID string, cols, rows int) error
	RunTerminalDetach(id, runID string)
}

type SSHResourcesBackend interface {
	SSHResourcesConfigPath() string
	OnSSHResourcesChanged(projectID string)
}

type ScreenCastBackend interface {
	ScreenCastAvailable() bool
	CaptureScreen(context.Context, model.Config, func(context.Context, model.Frame) error) error
}

type ShellBackend interface {
	ShellAttach(id string, cols, rows int) (model.ShellAttachResult, error)
	ShellFrame(id string) (model.ShellFrame, bool)
	ShellRaw(data []byte) error
	ShellResize(cols, rows int) error
	ShellDetach(id string)
}

type SyncPolicyBackend interface {
	SetSyncPolicy(deviceID string, policy localsync.Policy)
}

type TerminalSessionBackend interface {
	Attach(connID, runID string, cols, rows int) (model.ShellAttachResult, error)

	Frame(connID, runID string) (model.ShellFrame, bool)

	Raw(connID, runID string, data []byte) error

	Resize(connID, runID string, cols, rows int) error

	Detach(connID, runID string)

	Serves(runID string) bool
}

type Transport interface {
	OpenClient(ctx context.Context, cfg ClientConfig) (PairedClient, error)

	Close() error
}

type TunnelOpener interface {
	OpenTunnel(ctx context.Context, cfg ClientConfig, host string, port int) (StreamConn, error)
}

func ValidBlobID(id string) bool { return IsHexID(id, 64) }

type StreamConn interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
}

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
