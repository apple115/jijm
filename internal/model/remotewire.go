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

type BlobCheckResult struct {
	Missing []string `json:"missing"`
}

type BlobGetResult struct {
	Data []byte `json:"data"`
	Next int64  `json:"next"`
	EOF  bool   `json:"eof"`
}

type BlobPutResult struct {
	Received uint64 `json:"received"`
}

type BotBoardGroup struct {
	Key   string        `json:"key"`
	Title string        `json:"title"`
	Rows  []BotBoardRow `json:"rows"`
}

func BotBoardGroupKeys() []string {
	return append([]string(nil), botBoardGroupOrder...)
}

type BotBoardResult struct {
	ProjectID string          `json:"project_id"`
	Groups    []BotBoardGroup `json:"groups"`
}

type BotBoardRow struct {
	ChatID         string `json:"chat_id"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	LastActivityMS int64  `json:"last_activity_ms"`
}

type BotCreateResult struct {
	BotID     string `json:"bot_id"`
	ProjectID string `json:"project_id"`
	ChatID    string `json:"chat_id"`
	Name      string `json:"name"`
}

type BotDeleteResult struct {
	HomeID          string   `json:"home_id"`
	BotID           string   `json:"bot_id"`
	ArchivedChatIDs []string `json:"archived_chat_ids,omitempty"`
	UnassignedIDs   []string `json:"unassigned_project_ids,omitempty"`
}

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

type BotGoalProgress struct {
	AtMS       int64  `json:"at_ms"`
	Conclusion string `json:"conclusion"`
}

type BotGoalStep struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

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

type BotMemoryPending struct {
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	Kind      string `json:"kind"`
	Body      string `json:"body"`
	CreatedMS int64  `json:"created_ms"`
}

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

type BotMemoryTombstone struct {
	ProjectID string `json:"project_id,omitempty"`
	BotID     string `json:"bot_id,omitempty"`
	Scope     string `json:"scope,omitempty"`
	ID        string `json:"id"`
	Body      string `json:"body"`
	DeletedMS int64  `json:"deleted_ms"`
}

type BotOwnerResult struct {
	ProjectID string `json:"project_id"`
	HomeID    string `json:"home_id,omitempty"`
	BotID     string `json:"bot_id,omitempty"`
}

type BotRenameResult struct {
	ChatID string `json:"chat_id"`
	Name   string `json:"name"`
}

type BotRenamer interface {
	RenameBot(chatID, name string) (BotRenameResult, error)
}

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

type ChatActivity struct {
	ID          string    `json:"id"`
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

type ChatAgentStatus struct {
	ChatID     string         `json:"chat_id"`
	Version    uint64         `json:"version,omitempty"`
	Activities []ChatActivity `json:"activities"`
}

type ChatAttachmentRef struct {
	Index     int    `json:"index,omitempty"`
	BlobID    string `json:"blob_id"`
	Name      string `json:"name"`
	MediaType string `json:"media_type,omitempty"`
	Size      int64  `json:"size,omitempty"`
}

type ChatAttachmentUpload struct {
	BlobID    string `json:"blob_id"`
	Name      string `json:"name"`
	MediaType string `json:"media_type,omitempty"`
	Size      int64  `json:"size,omitempty"`
}

type ChatBtwState struct {
	ChatID  string        `json:"chat_id"`
	Version uint64        `json:"version,omitempty"`
	Open    bool          `json:"open"`
	Working bool          `json:"working"`
	Error   string        `json:"error,omitempty"`
	Turns   []ChatBtwTurn `json:"turns"`
}

type ChatBtwTurn struct {
	ID       string   `json:"id"`
	Question string   `json:"question"`
	Answer   string   `json:"answer,omitempty"`
	Tools    []string `json:"tools,omitempty"`
	Working  bool     `json:"working"`
	Error    string   `json:"error,omitempty"`
}

type ChatCommand struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	ArgumentHint string   `json:"argument_hint"`
	Aliases      []string `json:"aliases,omitempty"`
	Builtin      bool     `json:"builtin,omitempty"`
}

type ChatCommandsResult struct {
	Commands []ChatCommand `json:"commands"`
	Loaded   bool          `json:"loaded"`
	Error    string        `json:"error,omitempty"`
	Revision uint64        `json:"revision"`
}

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

type ChatImageRef struct {
	Index     int    `json:"index"`
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
}

type ChatImageResult struct {
	MediaType string `json:"media_type"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Data      []byte `json:"data"`
}

type ChatImageUpload struct {
	BlobID    string `json:"blob_id,omitempty"`
	Name      string `json:"name,omitempty"`
	MediaType string `json:"media_type"`
	Data      []byte `json:"data,omitempty"`
}

type ChatItem struct {
	ID          string `json:"id"`
	ReplyTo     string `json:"reply_to,omitempty"`
	Kind        string `json:"kind"`
	Text        string `json:"text"`
	CreatedMS   int64  `json:"created_ms,omitempty"`
	RunID       string `json:"run_id"`
	ToolName    string `json:"tool_name"`
	ToolDetail  string `json:"tool_detail"`
	ToolSummary string `json:"tool_summary"`

	ToolInput       json.RawMessage `json:"tool_input,omitempty"`
	Files           []ChatFileRef   `json:"files,omitempty"`
	ToolDone        bool            `json:"tool_done"`
	ToolOK          bool            `json:"tool_ok"`
	ToolUnknown     bool            `json:"tool_unknown"`
	PermissionID    int             `json:"permission_id"`
	PermissionState string          `json:"permission_state"`
	PermissionNote  string          `json:"permission_note"`
	PermissionError string          `json:"permission_error"`

	Questions []ChatQuestion `json:"questions,omitempty"`

	QuestionAnswers map[string]string `json:"question_answers,omitempty"`
	HasImages       bool              `json:"has_images"`

	IsErr bool `json:"is_err,omitempty"`

	Images []ChatImageRef `json:"images,omitempty"`

	HasAttachments bool `json:"has_attachments,omitempty"`

	Attachments []ChatAttachmentRef `json:"attachments,omitempty"`

	ExecState   string `json:"exec_state,omitempty"`
	ExecAttempt int    `json:"exec_attempt,omitempty"`
	ExecError   string `json:"exec_error,omitempty"`
}

type ChatPrompt struct {
	ItemID   string `json:"item_id"`
	Tool     string `json:"tool"`
	Question bool   `json:"question,omitempty"`
}

type ChatQuestion struct {
	Header      string               `json:"header"`
	Question    string               `json:"question"`
	MultiSelect bool                 `json:"multi_select"`
	Options     []ChatQuestionOption `json:"options"`
}

type ChatQuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type ChatReplyAttention struct {
	Kind    string `json:"kind"`
	ItemID  string `json:"item_id"`
	Summary string `json:"summary"`
}

type ChatSettings struct {
	Engine     string               `json:"engine,omitempty"`
	EngineName string               `json:"engine_name,omitempty"`
	Engines    []ChatSettingsChoice `json:"engines,omitempty"`
	Model      string               `json:"model"`
	ModelName  string               `json:"model_name"`

	EffectiveModel string `json:"effective_model,omitempty"`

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

type ChatSettingsChoice struct {
	Value string `json:"value"`
	Name  string `json:"name"`
}

type ChatSettingsMode struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type ChatSnapshot struct {
	Version   uint64     `json:"version"`
	Items     []ChatItem `json:"items"`
	Truncated bool       `json:"truncated"`

	ObservedRepo     string `json:"observed_repo,omitempty"`
	ObservedWorktree string `json:"observed_worktree,omitempty"`
	ObservedRev      uint64 `json:"observed_rev,omitempty"`
}

type ChatStop struct {
	Tool string `json:"tool"`
	ID   string `json:"id"`
}

type RemoteChatSummary struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	ProjectID     string `json:"project_id"`
	ProjectName   string `json:"project_name"`
	UpdatedMS     int64  `json:"updated_ms"`
	Preview       string `json:"preview"`
	Status        string `json:"status"`
	NeedsApproval bool   `json:"needs_approval"`

	TurnRunning *bool `json:"turn_running,omitempty"`

	CompletedTurnID string `json:"completed_turn_id,omitempty"`

	NeedsAnswer bool `json:"needs_answer,omitempty"`

	Unread bool `json:"unread,omitempty"`

	Hibernated     bool                `json:"hibernated,omitempty"`
	ReplyAttention *ChatReplyAttention `json:"reply_attention,omitempty"`
	Prompts        []ChatPrompt        `json:"prompts,omitempty"`
	RunIDs         []string            `json:"run_ids"`

	ArchivedAt *int64 `json:"archived_at,omitempty"`

	Role string `json:"role,omitempty"`

	BotID string `json:"bot_id,omitempty"`

	ParentChat string `json:"parent_chat,omitempty"`
	HostID     string `json:"hostID,omitempty"`
}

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

	base64Len := ((len(compressed) + 2) / 3) * 4
	if base64Len >= len(raw) {
		return nil, false, nil
	}
	return compressed, true, nil
}

var ErrTunnelNeedsDirect = errors.New("remote: preview tunnel needs a direct connection")

type RemoteEvent struct {
	Name   string
	Data   json.RawMessage
	Binary []byte
}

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

func GenerateRelayHostKey() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf[:]), nil
}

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

type NewChatParams struct {
	ProjectID string
	ChatID    string
	Title     string
	AutoTitle *bool
	Settings  *NewChatSettings
}

type NewChatSettings struct {
	Engine *string `json:"engine,omitempty"`
	Model  *string `json:"model,omitempty"`
	Effort *string `json:"effort,omitempty"`
	Mode   *string `json:"mode,omitempty"`
}

type ProjectBotSummary struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

type ProjectSummary struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Machine string `json:"machine"`
	Path    string `json:"path"`
	HostID  string `json:"hostID,omitempty"`

	BotHome     bool   `json:"bot_home"`
	OwnerHomeID string `json:"owner_home_id"`
	OwnerBotID  string `json:"owner_bot_id"`

	Bots []ProjectBotSummary `json:"bots"`
}

type ProtocolError struct {
	Code    string
	Message string
}

const RelayCandidateAddr = "relay"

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

type SSHLogsPort interface {
	List(filename, project string) (map[string]SSHResource, error)
	Save(filename, project, id, password string, resource SSHResource) error
	Delete(filename, project, id string) error
	ProbeFingerprint(ctx context.Context, address, user string) (string, error)
	TestDocker(ctx context.Context, filename, project, id string) ([]SSHContainer, error)
	TestSource(ctx context.Context, filename, project, id, source string) error
	Recent(filename, project, target string) ([]SSHLogsAuditEntry, error)
}

type ServerHello struct {
	ServerVersion string `json:"server_version"`
	HostAPI       int    `json:"host_api"`
	Domains       uint32 `json:"domains"`
	ChatRestart   *bool  `json:"chat_restart"`

	SyncEpoch  string                `json:"sync_epoch"`
	ScreenCast *ScreenCastCapability `json:"screen_cast,omitempty"`
}

type ShellAttachResult struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

type ShellFrame struct {
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
	Data []byte `json:"data"`
	AtMS int64  `json:"at_ms"`

	RunID string `json:"run_id,omitempty"`

	Closed   bool   `json:"closed,omitempty"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Error    string `json:"error,omitempty"`
}

type ShellStatusResult struct {
	State   string `json:"state"`
	Status  string `json:"status"`
	Host    string `json:"host"`
	Cwd     string `json:"cwd"`
	Running bool   `json:"running"`
}

type ShellTextResult struct {
	ShellStatusResult
	Text string `json:"text"`
	AtMS int64  `json:"at_ms"`
}

type RemoteSnapshot struct {
	Version  uint64              `json:"version"`
	Chats    []RemoteChatSummary `json:"chats"`
	Runs     []RunSummary        `json:"runs"`
	Projects []ProjectSummary    `json:"projects"`
}

type SyncResult struct {
	Messages     []localsync.Message `json:"messages"`
	MessagesZstd []byte              `json:"messages_zstd,omitempty"`
	More         bool                `json:"more"`

	SyncEpoch string `json:"sync_epoch,omitempty"`
}

type TerminalText struct {
	Text     string `json:"text"`
	Complete bool   `json:"complete"`
	AtMS     int64  `json:"at_ms"`
	Address  string `json:"-"`
}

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

func newDeviceID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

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
			return fmt.Errorf("remote: pairing host kind %q is not macos, linux, vps or windows", p.HostKind)
		}
	}
	return nil
}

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

const MaxFrameSize = 1 << 20

const (
	ProtocolVersion = 1

	HandshakeVersion = 2
	DefaultPort      = 47800
	MinPort          = 1024
	MaxPort          = 65535
	PSKSize          = 32

	PendingPairingTTL = 10 * time.Minute
)

const (
	SyncZstdMaxDecompressedBytes = 16 << 20
	SyncZstdMinBytes             = 1024
	SyncZstdMaxCompressedBytes   = 512 << 10
)

var pairingHostKinds = map[string]bool{"macos": true, "linux": true, "vps": true, "windows": true}

var (
	syncZstdOnce sync.Once
	syncZstdEnc  *zstd.Encoder
	syncZstdDec  *zstd.Decoder
	syncZstdErr  error
)

var (
	ErrCertificatePin = errors.New("remote: certificate fingerprint mismatch")

	ErrHandshake = errors.New("remote: handshake failed")

	ErrClientClosed = errors.New("remote: client closed")
)

const (
	DirectionC2S = 0
	DirectionS2C = 1
)

const (
	ALPN = "jijm/1"

	MaxChatImageBytes = 720 << 10

	MaxChatImages = 4

	MaxChatAttachments = 12

	MaxChatUploadBytes = MaxChatImageBytes

	MaxShellInputBytes = 4 << 10

	MaxShellTextBytes = 64 << 10

	MaxShellFrameBytes = 192 << 10

	MaxShellRawBytes = MaxTerminalRawBytes

	MaxShellCols = MaxTerminalCols
	MaxShellRows = MaxTerminalRows

	MaxBlobBytes = 32 << 20

	MaxBlobPutChunkBytes = 512 << 10

	MaxBlobGetBytes = 256 << 10

	MaxBlobCheckIDs = 256
)

var (
	ErrBusy         = errors.New("busy")
	ErrStale        = errors.New("stale")
	ErrUnknownRun   = errors.New("unknown_run")
	ErrUnsupported  = errors.New("unsupported")
	ErrUnknownImage = errors.New("unknown_image")

	ErrUnknownBlob = errors.New("unknown_blob")

	ErrStorageFull = errors.New("storage_full")

	ErrBlobInvalid = errors.New("invalid_blob_request")

	ErrSyncBacklog = errors.New("sync_backlog")

	ErrBotInvalid = errors.New("invalid_bot_rename")

	ErrChatRefused = errors.New("chat_refused")

	ErrChatTitleInvalid = errors.New("invalid_chat_title")
)

const (
	BotBoardRowsPerGroup = 100

	BotGoalsMax = 100

	BotMemoryEntriesMax = 200

	BotMemoryPendingMax    = 100
	BotMemoryTombstonesMax = 100

	BotGoalPlanMax     = 50
	BotGoalProgressMax = 50

	BotGoalLinksMax = 20

	BotBodyMaxBytes = 16 << 10

	BotResultBudgetBytes = 512 << 10
)

const (
	ChatActivityLoop = "loop"
	ChatActivityTodo = "todo"
	ChatActivityTask = "task"
)

const (
	ChatActivityPending   = "pending"
	ChatActivityRunning   = "running"
	ChatActivityDone      = "done"
	ChatActivityFailed    = "failed"
	ChatActivityCancelled = "cancelled"
)

const (
	ChatActivitySourceEngine = "engine"
	ChatActivitySourceHost   = "host"
)

var ErrRemoteUnknownChat = errors.New("unknown_chat")

const ServerVersion = "dev"
