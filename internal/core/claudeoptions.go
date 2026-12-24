package core

import "io"

// ClaudeOptions configures one long-lived ClaudeModel CLI process.
type ClaudeOptions struct {
	// SSHLogsMCPConfig configures the session-scoped SSH log tools.
	SSHLogsMCPConfig string
	// Cwd is the working directory for chat sessions. Bot sessions always run
	// in an isolated temporary empty directory instead.
	Cwd string
	// Resume continues a previous Claude CLI session id (chat mode only).
	Resume string
	// ForkSession passes --fork-session alongside Resume so an ephemeral side
	// query (/btw) branches from the main session without mutating it.
	ForkSession bool
	// NoSessionPersistence passes --no-session-persistence in chat mode so
	// ephemeral side queries (/btw) leave no session file on disk.
	NoSessionPersistence bool
	// SystemPrompt is appended to Claude Code's system prompt in chat mode, or
	// replaces the system prompt completely in bot mode (--system-prompt).
	SystemPrompt string
	// Model overrides the CLI's configured model when set.
	Model string
	// Effort is a per-chat override (low, medium, high, xhigh, max).
	Effort string
	// PermissionMode is "auto" (default) or "bypassPermissions" for chat mode.
	PermissionMode string
	// ChatID labels diagnostic stderr output.
	ChatID string
	// BotChat runs the isolated brain.ts-style bot protocol instead of chat mode.
	BotChat bool
	// BotContextProvider, when set in BotChat mode, is called right before each
	// turn spawns its isolated claude -p process so the bot receives fresh
	// dynamic context (latest project scene, memory core, recent conversation)
	// instead of a stale snapshot frozen at StartBot time. Returning empty keeps
	// the initial SystemPrompt.
	BotContextProvider func() string
	// IncludePartial controls --include-partial-messages in chat mode (default true).
	IncludePartial *bool
	// ClaudePath is the explicit path to the local claude CLI binary; empty
	// autodetects via JIJM_CLAUDE, PATH and standard install directories.
	ClaudePath string
	// HCPath is the resolved hc executable; its directory is prepended to PATH
	// so chat sessions can run `hc` even when launched from Finder.
	HCPath string
	// Stderr receives the CLI's stderr logs in chat mode; nil defaults to os.Stderr.
	// Bot mode discards stderr unless explicitly provided.
	Stderr io.Writer
}
