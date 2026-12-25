package core

import (
	"context"
	"encoding/json"
	"time"

	"jijm/internal/doc"
	"jijm/internal/model"
)

type SyncStore interface {
	Snapshot(docID string) (json.RawMessage, doc.VV, error)
	OpsSince(docID string, vv doc.VV) ([]doc.Op, bool, error)
	Apply(docID string, ops []doc.Op) error
	VV(docID string) (doc.VV, error)
	Docs() ([]string, error)
}

type SyncStoreFactory interface {
	NewSyncStore(docs DocService, boundOnly bool) SyncStore
	NewClientSyncStore(docs DocService, hostID string, beginApply, endApply func()) SyncStore
}

type DocService interface {
	AdoptWorkspace(peerID string) error
	AppendChatItem(chatID string, item ChatItem) (string, error)
	Blob(blobID string) ([]byte, error)
	BlobRange(blobID string, offset, length int64) ([]byte, int64, bool, error)
	BlobSize(blobID string) (int64, error)
	BlobStored(blobID string) (bool, error)
	BotHistoryRows(projectID, botID string) ([]BotHistoryRow, error)
	BotHistoryRowsForChats(chatIDs []string) ([]BotHistoryRow, error)
	BotMemoryRows() map[string]doc.BotMemoryRecord
	CanAdoptWorkspace(peerID string) (bool, error)
	ChatHostBinding(projectID string) (hostID, name string)
	ChatExecCandidates(chatID string) ([]ChatExecItem, bool, error)
	ChatExecItem(chatID, itemID string) (ChatExecItem, bool, error)
	ChatItemExec(chatID, itemID string) (string, bool, error)
	ClaimChatExec(chatID, itemID string, wantAttempt int) (ChatExecItem, int, bool, error)
	ChatList() []Chat
	ChatMeta(chatID string) (Chat, bool)
	ChatTitle(chatID string) (string, bool)
	ChatSummary(chatID string) (model.ChatSummary, bool)
	ChatsReferencingBlob(blobID string) []string
	ClearChatSession(chatID string) error
	Close() error
	CompareAndSetBotMemory(id string, data []byte, deleted bool, expected doc.Stamp) (doc.BotMemoryRecord, error)
	CreateChatRow(chat Chat) error
	DeviceID() string
	LoadChats(ctx context.Context) ([]Chat, error)
	LoadProjects(ctx context.Context) ([]Project, error)
	DocGet(ctx context.Context, name string) (json.RawMessage, uint64, error)
	Dir() string
	EnsureProjectBot(projectID string, now time.Time) (Bot, bool, error)
	ExecChatIDs() []string
	Flush(ctx context.Context) error
	HasBlob(blobID string) bool
	HostName(hostID string) string
	LoadChatItems(chatID string) ([]ChatItem, error)
	LoadChatItemsPage(chatID string, beforeIndex, limit int) (ChatItemsPage, error)
	SearchChatItemsInChat(chatID, query string, limit int) ([]ChatInThreadMatch, error)
	ChatTurnSummaries(chatID string) ([]ChatTurnSummary, error)
	ChatFileChanges(chatID string) ([]ChatFileRef, error)
	LoadChatSnapshot(chatID, snapshotID string) ([]byte, bool, error)
	MaterializeBlob(blobID, dest string) error
	ProjectBots(projectID string) ([]Bot, error)
	ProjectDeleted(projectID string) bool
	ProjectHostBinding(projectID string) string
	ProjectList() []Project
	PutBlob(data []byte) (string, error)
	PutChatBlobs(chatID string, images []ChatImage) error
	RemoveChat(id string) error
	RebindChatHost(chatID, hostID string) error
	RebindProjectHost(projectID, hostID string) ([]string, error)
	RemoveProject(id string) error
	RetryChatItem(chatID, itemID string) (int, error)
	SearchHistoryChatIDs(projectID, botID, terms string) ([]string, bool, error)
	SetChatItemExec(chatID, itemID, state string, attempt int, errText string) error
	SetChatItemFields(chatID, itemID string, fields map[string]any) error
	SetChatItemText(chatID, itemID, text string) error
	SetDocumentChangeHook(fn func(docID string))
	StartupChatExecScan() ([]string, error)
	Store() *doc.Store
	SyncChatBlobRefs(docID string) ([]model.SyncBlobRef, doc.VV, error)
	SyncVV(docID string) (doc.VV, error)
	TouchLocalHost() error
	UpdateChatFields(chat Chat) error
	UpdateProjectBot(bot Bot) (Bot, error)
	UpsertProject(project Project) error
	WorkspaceID() string
}
