package main

import (
	"context"

	"jijm/internal/host"
	"jijm/internal/remote"
)

func (h fixtureHost) ChatTerminals() host.ChatTerminals {
	return fixtureChatTerminals{}
}

type fixtureChatTerminals struct{}

func (fixtureChatTerminals) Supported() bool { return false }

func (fixtureChatTerminals) List(_ context.Context, _ string) ([]host.ChatTerminalInfo, error) {
	return []host.ChatTerminalInfo{}, nil
}

func (fixtureChatTerminals) Create(_ context.Context, _ string, _ host.CreateChatTerminalReq) (host.ChatTerminalInfo, error) {
	return host.ChatTerminalInfo{}, remote.ErrUnsupported
}

func (fixtureChatTerminals) Close(_ context.Context, _, _ string) error {
	return remote.ErrUnsupported
}

func (fixtureChatTerminals) CloseAll(_ context.Context, _ string) error {
	return remote.ErrUnsupported
}
