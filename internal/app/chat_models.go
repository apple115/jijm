package app

import (
	"slices"
	"strings"

	"jijm/internal/chatengine"
)

func (a *App) chatModel(c *chatState) string {
	if c != nil && c.meta.Model != "" {
		return c.meta.Model
	}
	if c != nil && chatEngineID(c.meta) != chatengine.Claude {
		return ""
	}
	return a.cfg.Model
}

func resolveWireModel(c *chatState, value string) string {
	value = strings.TrimSpace(value)
	if c == nil || value == "" {
		return value
	}
	for _, model := range c.models {
		if model.Value == value && strings.TrimSpace(model.ResolvedModel) != "" {
			return strings.TrimSpace(model.ResolvedModel)
		}
	}
	return value
}

func sameWireModel(c *chatState, left, right string) bool {
	return resolveWireModel(c, left) == resolveWireModel(c, right)
}

func (a *App) setChatModel(c *chatState, value string) {
	if c == nil {
		return
	}
	value = strings.TrimSpace(value)
	if isCatalogEngine(c.meta) {
		if choices := chatengine.CatalogEffortChoices(c.models, value); choices != nil && !slices.Contains(choices, c.meta.Effort) {
			c.meta.Effort = ""
		}
	}
	c.meta.Model = value
	c.noteUsed()
	c.modelError = ""
	c.modelRestarts = 0
	a.saveChats()
	a.chatSessionFor(c).SetModel(value)
}
