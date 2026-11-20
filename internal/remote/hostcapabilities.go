package remote

import (
	"strings"

	"jijm/internal/host"
)

type ChatCapabilitiesBackend interface {
	ChatCapabilities(chatID string) (CapabilitySnapshot, error)
	SaveChatCapabilities(chatID string, save CapabilitySave) (CapabilitySnapshot, error)
	ImportChatSkill(chatID, dir string) (ManagedSkill, error)
	ChatMCPAction(chatID, action, name string) error
}

type ChatRestartBackend interface {
	RestartChat(chatID string) error
}

func (c *conn) serveChatCapabilities(id int64, backend ChatCapabilitiesBackend, chatID string) {
	var result CapabilitySnapshot
	var callErr error
	if !c.srv.callUI(func() { result, callErr = backend.ChatCapabilities(chatID) }) {
		c.respondError(id, "not_ready", "desktop is busy")
		return
	}
	if callErr != nil {
		c.respondError(id, errorCode(callErr), callErr.Error())
		return
	}
	c.respond(id, nonNilCapabilitySnapshot(result))
}

func (c *conn) serveChatCapabilitiesSave(id int64, backend ChatCapabilitiesBackend, chatID string, save CapabilitySave) {
	var result CapabilitySnapshot
	var callErr error
	if !c.srv.callUI(func() { result, callErr = backend.SaveChatCapabilities(chatID, save) }) {
		c.respondError(id, "not_ready", "desktop is busy")
		return
	}
	if callErr != nil {
		c.respondError(id, errorCode(callErr), callErr.Error())
		return
	}
	c.respond(id, nonNilCapabilitySnapshot(result))
}

func (c *conn) serveChatCapabilitiesImport(id int64, backend ChatCapabilitiesBackend, chatID, dir string) {
	var result ManagedSkill
	var callErr error
	if !c.srv.callUI(func() { result, callErr = backend.ImportChatSkill(chatID, dir) }) {
		c.respondError(id, "not_ready", "desktop is busy")
		return
	}
	if callErr != nil {
		c.respondError(id, errorCode(callErr), callErr.Error())
		return
	}
	c.respond(id, result)
}

type capabilitySaveParams struct {
	ChatID   string         `json:"chat_id"`
	Revision string         `json:"revision"`
	Skills   []ManagedSkill `json:"skills"`
	MCP      []ManagedMCP   `json:"mcp"`
}

func (p capabilitySaveParams) save() CapabilitySave {
	save := CapabilitySave{Revision: p.Revision, Skills: p.Skills, MCP: p.MCP}
	if save.Skills == nil {
		save.Skills = []ManagedSkill{}
	}
	if save.MCP == nil {
		save.MCP = []ManagedMCP{}
	}
	return save
}

func validCapabilitySave(p capabilitySaveParams) bool {
	if strings.TrimSpace(p.ChatID) == "" {
		return false
	}
	if len(p.Skills) > host.CapabilityLimit || len(p.MCP) > host.CapabilityLimit {
		return false
	}
	for _, skill := range p.Skills {
		if len(skill.Document) > host.SkillDocumentLimit {
			return false
		}
	}
	return true
}

func validMCPAction(action string) bool {
	switch action {
	case "status", "apply", "reconnect":
		return true
	}
	return false
}

func nonNilCapabilitySnapshot(v CapabilitySnapshot) CapabilitySnapshot {
	if v.Skills == nil {
		v.Skills = []ManagedSkill{}
	}
	if v.MCP == nil {
		v.MCP = []ManagedMCP{}
	}
	return v
}
