package remote

import (
	"jijm/internal/core"
	"jijm/internal/model"
)

const LocalMobileMethod = "local.mobile"

type LocalMobileRequest = model.LocalMobileRequest

type LocalMobileDevice = model.LocalMobileDevice

type LocalMobileState = model.LocalMobileState

type LocalMobileResult = model.LocalMobileResult

type LocalMobileBackend = core.LocalMobileBackend

func (c *conn) handleLocalMobile(req request) {
	backend, ok := c.srv.backend.(LocalMobileBackend)
	if !c.local || !ok {
		c.respondError(req.ID, "unsupported", "mobile settings are only available on the local socket")
		return
	}
	var params LocalMobileRequest
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "invalid mobile settings request")
		return
	}
	var result LocalMobileResult
	if !c.srv.callUI(func() { result = backend.LocalMobile(params) }) {
		c.respondError(req.ID, "not_ready", "host is busy")
		return
	}
	c.respond(req.ID, result)
}
