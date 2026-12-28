package main

import "jijm/internal/model"

// EngineEnv makes the headless hostruntime an EngineEnvBackend: paired
// clients (e.g. the phone) manage this host's engine credential entries
// through the "engine.env" RPC, and the host judges and applies them.
func (r *hostRuntime) EngineEnv(req model.EngineEnvRequest) model.EngineEnvResult {
	if r.mobile == nil {
		return model.EngineEnvResult{Error: "engine env is unavailable"}
	}
	return r.mobile.EngineEnv(req)
}
