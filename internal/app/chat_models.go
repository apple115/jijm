package app

import (
	"strings"

	"jijm/internal/claude"
)

// chatModel resolves a chat override against the global preference.
func (a *App) chatModel(c *chatState) string {
	if c != nil && c.meta.Model != "" {
		return c.meta.Model
	}
	return a.cfg.Model
}

// resolveWireModel turns a model choice into the id sent over the wire.
// The SDK advertises aliases with their resolved id, and an alias sent to a
// process whose environment pins another model can be accepted without
// changing what runs. An empty override means the global preference, not the
// CLI's own default, so the two never disagree.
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

// wireChatModel is the explicit model the live sidecar should run.
func (a *App) wireChatModel(c *chatState) string {
	return resolveWireModel(c, a.chatModel(c))
}

// sameWireModel compares two model ids after resolving the aliases the SDK
// reported, so "sonnet" and its resolved id are not treated as a change.
func sameWireModel(c *chatState, left, right string) bool {
	return resolveWireModel(c, left) == resolveWireModel(c, right)
}

// modelProvider names an explicit provider prefix. Unprefixed Claude ids and
// aliases are Anthropic; other unprefixed custom ids stay unknown, so an
// unclear id never triggers an unnecessary restart.
func modelProvider(model string) string {
	model = strings.TrimSuffix(strings.TrimSpace(model), "[1m]")
	if model == "" {
		return ""
	}
	if i := strings.IndexByte(model, '/'); i > 0 {
		return strings.ToLower(model[:i])
	}
	switch model {
	case "default", "sonnet", "opus", "haiku":
		return "anthropic"
	}
	if strings.HasPrefix(model, "claude") {
		return "anthropic"
	}
	return ""
}

// providerMismatch reports a change the SDK cannot make in place. A fresh
// process is required because the provider and its credentials are fixed at
// startup.
func providerMismatch(current, next string) bool {
	a, b := modelProvider(current), modelProvider(next)
	return a != "" && b != "" && a != b
}

// setChatModel saves the choice immediately. Writes run off the UI thread
// in selection order, so a slow pipe cannot freeze typing or reorder clicks.
// The live model is only what a matching acknowledgement confirmed; the
// click itself never claims the switch happened. A cross-provider change
// replaces an idle sidecar instead of pretending set_model can cross it.
func (a *App) setChatModel(c *chatState, value string) {
	if c == nil {
		return
	}
	value = strings.TrimSpace(value)
	c.meta.Model = value
	c.placeholder = false
	c.modelError = ""
	c.modelRestarts = 0
	a.saveChats()
	if c.orch == nil {
		c.modelPending = false
		return
	}
	wire := a.wireChatModel(c)
	if providerMismatch(c.orchModel, wire) {
		c.modelPending = false
		a.syncChatModel(c)
		return
	}
	session, gen := c.orch, c.generation
	c.modelSeq++
	seq := c.modelSeq
	c.modelPending = true
	previous := c.modelWriteDone
	done := make(chan struct{})
	c.modelWriteDone = done
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		err := session.SetModel(wire, seq)
		if err != nil {
			// No acknowledgement can arrive for a command that never reached
			// the sidecar. The confirmed model is unchanged.
			a.submit(func() {
				if c.generation != gen || c.modelSeq != seq {
					return
				}
				c.modelPending = false
				c.modelError = err.Error()
				a.notify("切换模型失败："+err.Error(), true)
				a.correctChatModel(c)
			})
		}
	}()
}

// onModel applies a model frame. Only the acknowledgement for the latest
// request may change the confirmed model; an uncorrelated frame from an old
// sidecar is display-only and cannot confirm a pending selection.
func (a *App) onModel(c *chatState, m claude.Message) {
	if c == nil {
		return
	}
	if m.RequestID != 0 {
		if m.RequestID != c.modelSeq || !c.modelPending {
			return
		}
		c.modelPending = false
		c.modelError = ""
		c.modelRestarts = 0
		c.currentModel = m.Model
		c.orchModel = m.Model
		return
	}
	if c.modelPending {
		return
	}
	c.currentModel = m.Model
}

// onModelError handles a scoped set_model failure. The previously confirmed
// model stays in force (and on screen); the selection is not reported as
// applied. An idle sidecar is rebuilt once so the next process starts with
// the chosen model.
func (a *App) onModelError(c *chatState, m claude.Message) {
	if c == nil {
		return
	}
	if m.RequestID != 0 {
		if m.RequestID != c.modelSeq || !c.modelPending {
			return
		}
	} else if !c.modelPending {
		return
	}
	c.modelPending = false
	c.modelError = m.Error
	if !a.stopping {
		a.notify("切换模型失败："+m.Error, true)
	}
	a.correctChatModel(c)
}

// correctChatModel rebuilds an idle sidecar once so it starts with the
// confirmed selection. A working or queued chat defers to turn_end's
// syncChatModel; modelRestarts keeps a permanently unusable model from
// restarting every turn.
func (a *App) correctChatModel(c *chatState) {
	if c == nil || c.orch == nil || a.runCtx == nil || a.stopping {
		return
	}
	if sameWireModel(c, c.orchModel, a.wireChatModel(c)) {
		return
	}
	if c.orchWorking || c.orchStarting || c.orchActing || c.sending || c.orchQueued > 0 {
		return
	}
	if c.modelRestarts >= 1 {
		return
	}
	c.modelRestarts++
	a.restartChatOrchestrator(c)
}
