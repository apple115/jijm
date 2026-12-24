package remote

import (
	"context"
	"jijm/internal/core"
	"jijm/internal/model"
	"strings"
	"time"
)

const hostChatTerminalTimeout = 20 * time.Second

func hostChatTerminalList(c *conn, h core.HostPort, req request) {
	var params struct {
		ChatID string `json:"chat_id"`
	}
	if err := decodeParams(req.Params, &params); err != nil || strings.TrimSpace(params.ChatID) == "" {
		c.respondError(req.ID, "bad_request", "chat_id required")
		return
	}
	ct := h.ChatTerminals()
	if ct == nil || !ct.Supported() {
		c.respondError(req.ID, "unsupported", "chat terminals unavailable")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostChatTerminalTimeout)
		defer cancel()
		items, err := ct.List(ctx, strings.TrimSpace(params.ChatID))
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		if items == nil {
			items = []model.ChatTerminalInfo{}
		}
		c.respond(req.ID, map[string]any{"terminals": items})
	}()
}

func hostChatTerminalCreate(c *conn, h core.HostPort, req request) {
	var params struct {
		ChatID    string `json:"chat_id"`
		ProjectID string `json:"project_id"`
		Cwd       string `json:"cwd"`
	}
	if err := decodeParams(req.Params, &params); err != nil || strings.TrimSpace(params.ChatID) == "" {
		c.respondError(req.ID, "bad_request", "chat_id required")
		return
	}
	ct := h.ChatTerminals()
	if ct == nil || !ct.Supported() {
		c.respondError(req.ID, "unsupported", "chat terminals unavailable")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostChatTerminalTimeout)
		defer cancel()
		info, err := ct.Create(ctx, strings.TrimSpace(params.ChatID), model.CreateChatTerminalReq{
			ProjectID: strings.TrimSpace(params.ProjectID),
			Cwd:       strings.TrimSpace(params.Cwd),
		})
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, info)
	}()
}

func hostChatTerminalClose(c *conn, h core.HostPort, req request) {
	var params struct {
		ChatID  string `json:"chat_id"`
		Address string `json:"address"`
	}
	if err := decodeParams(req.Params, &params); err != nil || strings.TrimSpace(params.ChatID) == "" {
		c.respondError(req.ID, "bad_request", "chat_id required")
		return
	}
	if strings.TrimSpace(params.Address) == "" {
		c.respondError(req.ID, "bad_request", "address required")
		return
	}
	ct := h.ChatTerminals()
	if ct == nil || !ct.Supported() {
		c.respondError(req.ID, "unsupported", "chat terminals unavailable")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostChatTerminalTimeout)
		defer cancel()
		if err := ct.Close(ctx, strings.TrimSpace(params.ChatID), strings.TrimSpace(params.Address)); err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, map[string]any{"ok": true})
	}()
}

func hostChatTerminalCloseAll(c *conn, h core.HostPort, req request) {
	var params struct {
		ChatID string `json:"chat_id"`
	}
	if err := decodeParams(req.Params, &params); err != nil || strings.TrimSpace(params.ChatID) == "" {
		c.respondError(req.ID, "bad_request", "chat_id required")
		return
	}
	ct := h.ChatTerminals()
	if ct == nil || !ct.Supported() {
		c.respondError(req.ID, "unsupported", "chat terminals unavailable")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostChatTerminalTimeout)
		defer cancel()
		if err := ct.CloseAll(ctx, strings.TrimSpace(params.ChatID)); err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, map[string]any{"ok": true})
	}()
}
