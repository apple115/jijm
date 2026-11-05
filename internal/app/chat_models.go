package app

import "strings"

// chatModel resolves a chat override against the global preference.
func (a *App) chatModel(c *chatState) string {
	if c != nil && c.meta.Model != "" {
		return c.meta.Model
	}
	return a.cfg.Model
}

// setChatModel saves the choice immediately. Writes run off the UI thread
// in selection order, so a slow pipe cannot freeze typing or reorder clicks.
func (a *App) setChatModel(c *chatState, value string) {
	if c == nil {
		return
	}
	value = strings.TrimSpace(value)
	c.meta.Model = value
	c.placeholder = false
	a.saveChats()
	if c.orch == nil {
		return
	}
	session, gen := c.orch, c.generation
	c.modelSeq++
	seq := c.modelSeq
	previous := c.modelWriteDone
	done := make(chan struct{})
	c.modelWriteDone = done
	// An empty wire value clears the SDK override. The metadata resolves
	// back to the global preference for future sidecar starts.
	c.orchModel = a.chatModel(c)
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		err := session.SetModel(value)
		a.submit(func() {
			if c.generation != gen || c.modelSeq != seq {
				return
			}
			if err != nil {
				a.notify("切换模型失败："+err.Error(), true)
			}
		})
	}()
}
