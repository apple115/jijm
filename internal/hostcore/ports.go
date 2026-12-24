package hostcore

import (
	"context"

	"jijm/internal/core"
	"jijm/internal/model"
)

// SSHLogsPort is the SSH-logs bridge the chat runtime needs: start the
// per-chat MCP bridge and report whether a project has an active SSH
// log resource. The production adapter lives in cmd/jijm-host (the
// composition root); tests inject their own. A nil port disables SSH
// log resources.
type SSHLogsPort interface {
	StartBridge(ctx context.Context, filename, project, chat string, allowed func(context.Context) bool) (string, func(), error)
	ListActive(filename, project string) (bool, error)
}

// EnginePort is the chat-engine surface the runtime needs: open a turn
// session, report catalog capabilities, and discover native models.
// The production adapter lives in cmd/jijm-host; the in-package
// startRuntimeSession seam remains for tests. A nil port disables
// engine-backed starts (ErrEngineUnsupported) unless tests override
// the seam.
type EnginePort interface {
	Open(ctx context.Context, id model.EngineID, opts core.EngineOptions) (core.Turn, error)
	CapabilitiesFor(id model.EngineID) model.EngineCapabilities
	DiscoverModels(ctx context.Context, id model.EngineID, cwd string) ([]model.EngineModel, error)
}
