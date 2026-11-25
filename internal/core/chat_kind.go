package core

// ChatKind says what one row of the conversation is.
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
