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
	MigrationDone() bool
	SetReplicaHost(string)
	SetBlobPruneLogf(func(string, ...any))
	SetWriteErrorHook(func(error))
	SweepOrphanBlobsAsync(time.Duration, func(error))
	SetDocumentChangeHook(func(string))
	SetBlobStoredHook(func(string))
	SetActiveChatDoc(string)
	ChatList() []core.Chat
	ChatMeta(string) (core.Chat, bool)
	ProjectList() []core.Project
	UpsertProject(core.Project) error
	ChatTitle(string) (string, bool)
	ChatHostBinding(string) (string, string)
	ProjectHostBinding(string) string
	HostName(string) string
	ProjectDeleted(string) bool
	CreateChatRow(core.Chat) error
	RemoveChat(id string) error
	RebindChatHost(string, string) error
	RebindProjectHost(string, string) ([]string, error)
	AppendChatItem(string, core.ChatItem) (string, error)
	RetryChatItem(string, string) (int, error)
	SetChatItemText(string, string, string) error
	SetChatItemFields(string, string, map[string]any) error
	SetChatItemExec(string, string, string, int, string) error
	LoadChatItems(string) ([]core.ChatItem, error)
	TerminalPresets() []core.TerminalPreset
	UpsertTerminalPreset(core.TerminalPreset) error
	DeleteTerminalPreset(string) error
	BlobRange(string, int64, int64) ([]byte, int64, bool, error)
	RepairChatProjectBindings() (int, error)
	RepairChatSessionHosts() (int, error)
}

func (a *App) localStore() *localDocsService {
	service, _ := a.localDocs.(*localDocsService)
	return service
}
