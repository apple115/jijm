package host

import (
	"context"
	"jijm/internal/model"
	"strings"
)

const (
	// ChatTerminalAddressPrefix marks a terminal.attach run_id that targets a
	// chat terminal's raw hc address instead of a worker run id.
	ChatTerminalAddressPrefix = model.ChatTerminalAddressPrefix
	// MaxChatTerminals bounds how many terminals one chat can hold at once.
	MaxChatTerminals = 8
)

// ChatTerminalInfo describes one chat-scoped terminal living on a host.
type ChatTerminalInfo struct {
	Address   string `json:"address"`
	ChatID    string `json:"chat_id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Cwd       string `json:"cwd,omitempty"`
	StartedAt int64  `json:"started_at,omitempty"`
}

// CreateChatTerminalReq starts a new chat-scoped login shell terminal.
// ProjectID is an optional hint for brand-new draft chats not yet persisted on
// the host; persisted chats always resolve their project from the host's store.
type CreateChatTerminalReq struct {
	ProjectID string `json:"project_id,omitempty"`
	// Cwd names the chat's bound workspace on the host. Empty uses the
	// project root. The host ignores a path outside the project root.
	Cwd string `json:"cwd,omitempty"`
}

// ChatTerminals is the chat-scoped terminal domain served by a Host.
type ChatTerminals interface {
	Supported() bool
	List(ctx context.Context, chatID string) ([]ChatTerminalInfo, error)
	Create(ctx context.Context, chatID string, req CreateChatTerminalReq) (ChatTerminalInfo, error)
	Close(ctx context.Context, chatID, address string) error
	CloseAll(ctx context.Context, chatID string) error
}

// ChatTerminalsBackend is the host-local implementation supplied by jijm-host
// or embedded desktop.
type ChatTerminalsBackend interface {
	ListChatTerminals(ctx context.Context, chatID string) ([]ChatTerminalInfo, error)
	CreateChatTerminal(ctx context.Context, chatID string, req CreateChatTerminalReq) (ChatTerminalInfo, error)
	CloseChatTerminal(ctx context.Context, chatID, address string) error
	CloseChatTerminals(ctx context.Context, chatID string) error
}

type localChatTerminals struct {
	host *LocalHost
}

func (c localChatTerminals) Supported() bool {
	return c.host != nil && c.host.chatTerminals != nil
}

func (c localChatTerminals) List(ctx context.Context, chatID string) ([]ChatTerminalInfo, error) {
	if c.host == nil || c.host.chatTerminals == nil {
		return nil, ErrNotReady
	}
	items, err := c.host.chatTerminals.ListChatTerminals(ctx, strings.TrimSpace(chatID))
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []ChatTerminalInfo{}
	}
	return items, nil
}

func (c localChatTerminals) Create(ctx context.Context, chatID string, req CreateChatTerminalReq) (ChatTerminalInfo, error) {
	if c.host == nil || c.host.chatTerminals == nil {
		return ChatTerminalInfo{}, ErrNotReady
	}
	return c.host.chatTerminals.CreateChatTerminal(ctx, strings.TrimSpace(chatID), req)
}

func (c localChatTerminals) Close(ctx context.Context, chatID, address string) error {
	if c.host == nil || c.host.chatTerminals == nil {
		return ErrNotReady
	}
	return c.host.chatTerminals.CloseChatTerminal(ctx, strings.TrimSpace(chatID), strings.TrimSpace(address))
}

func (c localChatTerminals) CloseAll(ctx context.Context, chatID string) error {
	if c.host == nil || c.host.chatTerminals == nil {
		return ErrNotReady
	}
	return c.host.chatTerminals.CloseChatTerminals(ctx, strings.TrimSpace(chatID))
}

type remoteChatTerminals struct {
	host *RemoteHost
}

func (c remoteChatTerminals) Supported() bool {
	return c.host != nil && c.host.caps.HasChatTerminals()
}

func (c remoteChatTerminals) List(ctx context.Context, chatID string) ([]ChatTerminalInfo, error) {
	if c.host == nil || c.host.link == nil {
		return nil, ErrNotReady
	}
	if !c.Supported() {
		return nil, ErrOutdated
	}
	var res struct {
		Terminals []ChatTerminalInfo `json:"terminals"`
	}
	if err := c.host.call(ctx, "chat.terminal.list", map[string]any{
		"chat_id": strings.TrimSpace(chatID),
	}, &res); err != nil {
		return nil, err
	}
	if res.Terminals == nil {
		res.Terminals = []ChatTerminalInfo{}
	}
	return res.Terminals, nil
}

func (c remoteChatTerminals) Create(ctx context.Context, chatID string, req CreateChatTerminalReq) (ChatTerminalInfo, error) {
	if c.host == nil || c.host.link == nil {
		return ChatTerminalInfo{}, ErrNotReady
	}
	if !c.Supported() {
		return ChatTerminalInfo{}, ErrOutdated
	}
	params := map[string]any{
		"chat_id": strings.TrimSpace(chatID),
	}
	if pid := strings.TrimSpace(req.ProjectID); pid != "" {
		params["project_id"] = pid
	}
	if cwd := strings.TrimSpace(req.Cwd); cwd != "" {
		params["cwd"] = cwd
	}
	var info ChatTerminalInfo
	if err := c.host.call(ctx, "chat.terminal.create", params, &info); err != nil {
		return ChatTerminalInfo{}, err
	}
	return info, nil
}

func (c remoteChatTerminals) Close(ctx context.Context, chatID, address string) error {
	if c.host == nil || c.host.link == nil {
		return ErrNotReady
	}
	if !c.Supported() {
		return ErrOutdated
	}
	return c.host.call(ctx, "chat.terminal.close", map[string]any{
		"chat_id": strings.TrimSpace(chatID),
		"address": strings.TrimSpace(address),
	}, nil)
}

func (c remoteChatTerminals) CloseAll(ctx context.Context, chatID string) error {
	if c.host == nil || c.host.link == nil {
		return ErrNotReady
	}
	if !c.Supported() {
		return ErrOutdated
	}
	return c.host.call(ctx, "chat.terminal.close_all", map[string]any{
		"chat_id": strings.TrimSpace(chatID),
	}, nil)
}
