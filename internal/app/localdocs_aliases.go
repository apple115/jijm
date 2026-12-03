package app

import "jijm/internal/localstore"

type (
	localDocsService        = localstore.Service
	localSyncStore          = localstore.LocalSyncStore
	ChatExecItem            = localstore.ChatExecItem
	localProjectUpsert      = localstore.LocalProjectUpsert
	localChatUpsert         = localstore.LocalChatUpsert
	chatSessionOp           = localstore.ChatSessionOp
	hostBindingRepairCounts = localstore.HostBindingRepairCounts
	hostBindingRepairReport = localstore.HostBindingRepairReport
	hostBindingRepairMarker = localstore.HostBindingRepairMarker
	localHostUpsert         = localstore.HostUpsert
	chatItemAdd             = localstore.ChatItemAdd
	chatTextChunk           = localstore.ChatTextChunk
	localstoreMainGroupRow  = localstore.MainGroupRow
)

var (
	isMainGroupChatID            = localstore.IsMainGroupChatID
	openLocalDocs                = localstore.OpenService
	errLocalDocsClosed           = localstore.ErrClosed
	errLocalDocsLocked           = localstore.ErrLocked
	isLocalHexID                 = localstore.IsLocalHexID
	blobOrphanGrace              = localstore.BlobOrphanGrace
	syncWorkspaceDoc             = localstore.SyncWorkspaceDoc
	syncChatID                   = localstore.SyncChatID
	chatBlobID                   = localstore.ChatBlobID
	sameChatFileRefs             = localstore.SameChatFileRefs
	chatFilesFieldValue          = localstore.ChatFilesFieldValue
	errWorkspaceNotEmpty         = localstore.ErrWorkspaceNotEmpty
	errWorkspaceJoined           = localstore.ErrWorkspaceJoined
	lostBotDefaultCreated        = localstore.LostBotDefaultCreated
	maxLoadedChatDocs            = localstore.MaxLoadedChatDocs
	localDocsDeviceFile          = localstore.DeviceFile
	localHostBindingRepairMarker = localstore.HostBindingRepairMarkerFile
	ErrSyncSnapshotStale         = localstore.ErrSyncSnapshotStale
	ErrSyncUnknownDocument       = localstore.ErrSyncUnknownDocument
	ErrSyncDeletedDocument       = localstore.ErrSyncDeletedDocument
	selectSyncOps                = localstore.SelectSyncOps
)
