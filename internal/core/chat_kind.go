package core

type ChatKind string

const (
	ChatUser       ChatKind = "user"
	ChatAssistant  ChatKind = "assistant"
	ChatTool       ChatKind = "tool"
	ChatNotice     ChatKind = "notice"
	ChatRun        ChatKind = "run"
	ChatPermission ChatKind = "permission"
)

const (
	PermissionPending = "pending"
	PermissionExpired = "expired"
)
