package main

import (
	"context"

	"jijm/internal/core"
	"jijm/internal/engine"
	"jijm/internal/model"
)

// engineAdapter is the production hostcore.EnginePort over the engine
// registry. It lives in the composition root so internal/hostcore
// stays free of the engine package.
type engineAdapter struct{}

func (engineAdapter) Open(ctx context.Context, id model.EngineID, opts core.EngineOptions) (core.Turn, error) {
	return engine.Open(ctx, id, opts)
}

func (engineAdapter) CapabilitiesFor(id model.EngineID) model.EngineCapabilities {
	return engine.CapabilitiesFor(id)
}

func (engineAdapter) DiscoverModels(ctx context.Context, id model.EngineID, cwd string) ([]model.EngineModel, error) {
	return engine.DiscoverModels(ctx, id, cwd)
}
