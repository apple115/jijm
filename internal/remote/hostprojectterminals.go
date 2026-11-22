package remote

import (
	"context"
	"strings"
	"time"

	"jijm/internal/host"
)

const hostProjectTerminalTimeout = 20 * time.Second

func hostProjectTerminalList(c *conn, h host.Host, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
	}
	if err := decodeParams(req.Params, &params); err != nil || strings.TrimSpace(params.ProjectID) == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	pt := h.ProjectTerminals()
	if pt == nil || !pt.Supported() {
		c.respondError(req.ID, "unsupported", "project terminals unavailable")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostProjectTerminalTimeout)
		defer cancel()
		items, err := pt.List(ctx, host.ProjectRef{ProjectID: strings.TrimSpace(params.ProjectID)})
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		if items == nil {
			items = []host.ProjectTerminalInfo{}
		}
		c.respond(req.ID, map[string]any{"terminals": items})
	}()
}

func hostProjectTerminalCreate(c *conn, h host.Host, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Name      string `json:"name"`
		Command   string `json:"command"`
		PresetID  string `json:"preset_id"`
	}
	if err := decodeParams(req.Params, &params); err != nil || strings.TrimSpace(params.ProjectID) == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	pt := h.ProjectTerminals()
	if pt == nil || !pt.Supported() {
		c.respondError(req.ID, "unsupported", "project terminals unavailable")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostProjectTerminalTimeout)
		defer cancel()
		info, err := pt.Create(ctx, host.ProjectRef{ProjectID: strings.TrimSpace(params.ProjectID)}, host.CreateProjectTerminalReq{
			Name:     strings.TrimSpace(params.Name),
			Command:  strings.TrimSpace(params.Command),
			PresetID: strings.TrimSpace(params.PresetID),
		})
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, info)
	}()
}

func hostProjectTerminalRead(c *conn, h host.Host, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Address   string `json:"address"`
		Lines     int    `json:"lines"`
	}
	if err := decodeParams(req.Params, &params); err != nil || strings.TrimSpace(params.ProjectID) == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	if strings.TrimSpace(params.Address) == "" {
		c.respondError(req.ID, "bad_request", "address required")
		return
	}
	pt := h.ProjectTerminals()
	if pt == nil || !pt.Supported() {
		c.respondError(req.ID, "unsupported", "project terminals unavailable")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostProjectTerminalTimeout)
		defer cancel()
		res, err := pt.Read(ctx, host.ProjectRef{ProjectID: strings.TrimSpace(params.ProjectID)}, strings.TrimSpace(params.Address), params.Lines)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, res)
	}()
}

func hostProjectTerminalSend(c *conn, h host.Host, req request) {
	var params struct {
		ProjectID string   `json:"project_id"`
		Address   string   `json:"address"`
		Text      string   `json:"text"`
		Keys      []string `json:"keys"`
	}
	if err := decodeParams(req.Params, &params); err != nil || strings.TrimSpace(params.ProjectID) == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	if strings.TrimSpace(params.Address) == "" {
		c.respondError(req.ID, "bad_request", "address required")
		return
	}
	if params.Text == "" && len(params.Keys) == 0 {
		c.respondError(req.ID, "bad_request", "text or keys required")
		return
	}
	pt := h.ProjectTerminals()
	if pt == nil || !pt.Supported() {
		c.respondError(req.ID, "unsupported", "project terminals unavailable")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostProjectTerminalTimeout)
		defer cancel()
		err := pt.Send(ctx, host.ProjectRef{ProjectID: strings.TrimSpace(params.ProjectID)}, host.ProjectTerminalSendReq{
			Address: strings.TrimSpace(params.Address),
			Text:    params.Text,
			Keys:    params.Keys,
		})
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, map[string]any{"ok": true})
	}()
}

func hostProjectTerminalRename(c *conn, h host.Host, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Address   string `json:"address"`
		Name      string `json:"name"`
	}
	if err := decodeParams(req.Params, &params); err != nil || strings.TrimSpace(params.ProjectID) == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	if strings.TrimSpace(params.Address) == "" || strings.TrimSpace(params.Name) == "" {
		c.respondError(req.ID, "bad_request", "address and name required")
		return
	}
	pt := h.ProjectTerminals()
	if pt == nil || !pt.Supported() {
		c.respondError(req.ID, "unsupported", "project terminals unavailable")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostProjectTerminalTimeout)
		defer cancel()
		err := pt.Rename(ctx, host.ProjectRef{ProjectID: strings.TrimSpace(params.ProjectID)}, strings.TrimSpace(params.Address), strings.TrimSpace(params.Name))
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, map[string]any{"ok": true})
	}()
}

func hostProjectTerminalClose(c *conn, h host.Host, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Address   string `json:"address"`
	}
	if err := decodeParams(req.Params, &params); err != nil || strings.TrimSpace(params.ProjectID) == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	if strings.TrimSpace(params.Address) == "" {
		c.respondError(req.ID, "bad_request", "address required")
		return
	}
	pt := h.ProjectTerminals()
	if pt == nil || !pt.Supported() {
		c.respondError(req.ID, "unsupported", "project terminals unavailable")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostProjectTerminalTimeout)
		defer cancel()
		err := pt.Close(ctx, host.ProjectRef{ProjectID: strings.TrimSpace(params.ProjectID)}, strings.TrimSpace(params.Address))
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, map[string]any{"ok": true})
	}()
}
