package remote

import "errors"

const LocalMobileMethod = "local.mobile"

type LocalMobileRequest struct {
	Action   string `json:"action"`
	Enabled  *bool  `json:"enabled,omitempty"`
	Port     int    `json:"port,omitempty"`
	URL      string `json:"url,omitempty"`
	DeviceID string `json:"device_id,omitempty"`
	Name     string `json:"name,omitempty"`
}

type LocalMobileDevice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	LastSeen int64  `json:"last_seen"`
}

type LocalMobileState struct {
	Enabled        bool                `json:"enabled"`
	Port           int                 `json:"port"`
	Listening      bool                `json:"listening"`
	Hosts          []string            `json:"hosts,omitempty"`
	Connected      int                 `json:"connected"`
	Error          string              `json:"error,omitempty"`
	Devices        []LocalMobileDevice `json:"devices,omitempty"`
	RelayEnabled   bool                `json:"relay_enabled"`
	RelayURL       string              `json:"relay_url,omitempty"`
	RelayRoom      string              `json:"relay_room,omitempty"`
	RelayConnected bool                `json:"relay_connected"`
	RelayError     string              `json:"relay_error,omitempty"`
}

type LocalMobileResult struct {
	State    LocalMobileState `json:"state"`
	DeviceID string           `json:"device_id,omitempty"`
	URI      string           `json:"uri,omitempty"`
	Error    string           `json:"error,omitempty"`
}

type LocalMobileBackend interface {
	LocalMobile(LocalMobileRequest) LocalMobileResult
}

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

func (r LocalMobileResult) Err() error {
	if r.Error == "" {
		return nil
	}
	return errors.New(r.Error)
}
