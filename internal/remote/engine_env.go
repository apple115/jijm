package remote

import (
	"jijm/internal/core"
	"jijm/internal/model"
)

const EngineEnvMethod = "engine.env"

type EngineEnvRequest = model.EngineEnvRequest

type EngineEnvEntryView = model.EngineEnvEntryView

type EngineEnvResult = model.EngineEnvResult

type EngineEnvBackend = core.EngineEnvBackend

// handleEngineEnv serves paired-client management of this host's engine
// credentials. Unlike local.mobile it is available on paired (direct or
// relayed) connections, not only the local socket: the whole point is a
// client configuring a remote host. Values never appear in results.
func (c *conn) handleEngineEnv(req request) {
	backend, ok := c.srv.backend.(EngineEnvBackend)
	if !ok {
		c.respondError(req.ID, "unsupported", "this host does not support engine env management")
		return
	}
	var params EngineEnvRequest
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "invalid engine env request")
		return
	}
	c.respond(req.ID, backend.EngineEnv(params))
}
