package app

import (
	"time"

	"jijm/internal/core"
)

type localDocsAPI interface {
	core.DocStore
	DeviceID() string
	WorkspaceID() string
	Dir() string
	Close() error
	SetReplicaHost(string)
	SetBlobPruneLogf(func(string, ...any))
	SetWriteErrorHook(func(error))
	SweepOrphanBlobsAsync(time.Duration, func(error))
	SetDocumentChangeHook(func(string))
	SetBlobStoredHook(func(string))
	SetActiveChatDoc(string)
	EvictIdleDocs()
	ChatList() []core.Chat
	ChatMeta(string) (core.Chat, bool)
	ProjectList() []core.Project
	ChatTitle(string) (string, bool)
	ChatHostBinding(string) (string, string)
	ProjectHostBinding(string) string
	HostName(string) string
	ProjectDeleted(string) bool
	CreateChatRow(core.Chat) error
	RebindChatHost(string, string) error
	RebindProjectHost(string, string) ([]string, error)
	AppendChatItem(string, core.ChatItem) (string, error)
	RetryChatItem(string, string) (int, error)
	SetChatItemText(string, string, string) error
	SetChatItemFields(string, string, map[string]any) error
	SetChatItemExec(string, string, string, int, string) error
	LoadChatItems(string) ([]core.ChatItem, error)
	LoadChatItemsPage(chatID string, beforeIndex, limit int) (core.ChatItemsPage, error)
	SearchChatItemsInChat(chatID, query string, limit int) ([]core.ChatInThreadMatch, error)
	ChatTurnSummaries(chatID string) ([]core.ChatTurnSummary, error)
	ChatFileChanges(chatID string) ([]core.ChatFileRef, error)
	LoadChatSnapshot(chatID, snapshotID string) ([]byte, bool, error)
	TerminalPresets() []core.TerminalPreset
	UpsertTerminalPreset(core.TerminalPreset) error
	DeleteTerminalPreset(string) error
	Assets() []core.Asset
	UpsertAsset(core.Asset) error
	DeleteAsset(string) error
	BlobRange(string, int64, int64) ([]byte, int64, bool, error)
	RepairChatProjectBindings() (int, error)
	RepairChatSessionHosts() (int, error)
}

func (a *App) localStore() *localDocsService {
	service, _ := a.localDocs.(*localDocsService)
	return service
}
