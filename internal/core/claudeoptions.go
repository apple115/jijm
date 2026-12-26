package core

import "io"

type ClaudeOptions struct {
	SSHLogsMCPConfig string

	Cwd string

	Resume string

	ForkSession bool

	NoSessionPersistence bool

	SystemPrompt string

	Model string

	Effort string

	PermissionMode string

	ChatID string

	BoardSocketPath string

	BotChat bool

	BotContextProvider func() string

	IncludePartial *bool

	ClaudePath string

	HCPath string

	Stderr io.Writer
}
