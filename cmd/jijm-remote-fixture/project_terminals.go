package main

import (
	"context"

	"jijm/internal/host"
	"jijm/internal/remote"
)

func (h fixtureHost) ProjectTerminals() host.ProjectTerminals {
	return fixtureProjectTerminals{}
}

type fixtureProjectTerminals struct{}

func (fixtureProjectTerminals) Supported() bool { return false }

func (fixtureProjectTerminals) List(_ context.Context, _ host.ProjectRef) ([]host.ProjectTerminalInfo, error) {
	return []host.ProjectTerminalInfo{}, nil
}

func (fixtureProjectTerminals) Create(_ context.Context, _ host.ProjectRef, _ host.CreateProjectTerminalReq) (host.ProjectTerminalInfo, error) {
	return host.ProjectTerminalInfo{}, remote.ErrUnsupported
}

func (fixtureProjectTerminals) Read(_ context.Context, _ host.ProjectRef, _ string, _ int) (host.ProjectTerminalReadResult, error) {
	return host.ProjectTerminalReadResult{}, remote.ErrUnsupported
}

func (fixtureProjectTerminals) Send(_ context.Context, _ host.ProjectRef, _ host.ProjectTerminalSendReq) error {
	return remote.ErrUnsupported
}

func (fixtureProjectTerminals) Rename(_ context.Context, _ host.ProjectRef, _, _ string) error {
	return remote.ErrUnsupported
}

func (fixtureProjectTerminals) Close(_ context.Context, _ host.ProjectRef, _ string) error {
	return remote.ErrUnsupported
}
