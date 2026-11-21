package remote

type ChatRestartBackend interface {
	RestartChat(chatID string) error
}
