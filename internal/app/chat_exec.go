package app

// Execution state of a phone-queued message (spec 9): the host writes
// item.exec before and after each turn so the phone can show 排队中/运行中/
// 完成/失败/已中断. Only rows the phone sent carry its document id; a row
// typed on this desktop keeps no exec state and stays out of that UI.

func (a *App) markPhoneItemQueued(c *chatState, rowID string) {
	row := phoneRow(c, rowID)
	if row == nil || row.ExecState == "queued" || row.ExecState == "running" || row.ExecState == "done" {
		return
	}
	a.setPhoneExec(c, row, "queued", 0, "")
}

func (a *App) markPhoneItemRunning(c *chatState, rowID string) {
	row := phoneRow(c, rowID)
	if row == nil || row.ExecState != "queued" {
		return
	}
	a.setPhoneExec(c, row, "running", 1, "")
}

func (a *App) markPhoneItemDone(c *chatState, rowID string) {
	row := phoneRow(c, rowID)
	if row == nil || (row.ExecState != "queued" && row.ExecState != "running") {
		return
	}
	attempt := row.ExecAttempt
	if attempt == 0 {
		attempt = 1
	}
	a.setPhoneExec(c, row, "done", attempt, "")
}

func (a *App) markPhoneItemFailed(c *chatState, rowID string, cause error) {
	row := phoneRow(c, rowID)
	if row == nil || (row.ExecState != "queued" && row.ExecState != "running") {
		return
	}
	attempt := row.ExecAttempt
	if attempt == 0 {
		attempt = 1
	}
	text := ""
	if cause != nil {
		text = cause.Error()
	}
	a.setPhoneExec(c, row, "error", attempt, text)
}

// notePhoneItemRunning records item.exec=running for a phone row without
// touching the UI projection: the turn runs off the UI thread, and the
// completion callback writes the terminal state there.
func (a *App) notePhoneItemRunning(c *chatState, rowID string) {
	if a.localDocs == nil || c == nil || rowID == "" {
		return
	}
	_ = a.localDocs.SetChatItemExec(
		c.meta.ID, rowID, "running", a.localDocs.DeviceID(), 1, "",
	)
}

// beginPhoneTurn starts (or queues) a turn whose row already exists in the
// document, so a re-sent item is executed without appending a second copy.
func (a *App) beginPhoneTurn(c *chatState) {
	if c == nil || len(c.pending) == 0 {
		return
	}
	a.markPhoneItemQueued(c, c.pending[len(c.pending)-1].id)
	c.resultErrorShown = false
	c.orchWorking = true
	c.orchErr = ""
	c.sending = true
	c.sendingGen = c.generation
	a.mirrorActive(c)
	if c.orch != nil {
		a.flushChatPending(c, c.orch, c.generation)
		return
	}
	a.startChatOrchestrator(c)
	c.sendingGen = c.generation
}

// adoptPhoneRowID gives a document-restored phone row the document id as its
// live id, the shape live phone sends already use. Without this, completion
// markers look for a phone row, find only msg:<doc id>, and leave item.exec
// at running.
func adoptPhoneRowID(c *chatState, itemID string) {
	if c == nil || itemID == "" {
		return
	}
	for i := range c.items {
		if c.items[i].DocID == itemID && c.items[i].ID != itemID {
			c.items[i].ID = itemID
			return
		}
	}
}

// phoneRow finds a row by its live id or document id. A desktop-typed row
// has a document id after it is persisted, so the document id alone does not
// make it a phone row; only rows the phone sent are given one before append.
func phoneRow(c *chatState, rowID string) *ChatItem {
	if c == nil || rowID == "" {
		return nil
	}
	for i := range c.items {
		if c.items[i].ID == rowID || (c.items[i].DocID != "" && c.items[i].DocID == rowID) {
			item := &c.items[i]
			// A phone row carries its document id as its row id; a row typed
			// here has a generated document id and a local msg:N id.
			if item.DocID == "" || item.ID != item.DocID {
				return nil
			}
			return item
		}
	}
	return nil
}

// setPhoneExec persists the state and mirrors it onto the live row so the
// next chat event carries it. A document failure is reported instead of
// pretending the phone saw the state.
func (a *App) setPhoneExec(c *chatState, row *ChatItem, state string, attempt int, errText string) {
	if a.localDocs == nil || row.DocID == "" {
		return
	}
	if err := a.localDocs.SetChatItemExec(c.meta.ID, row.DocID, state, a.localDocs.DeviceID(), attempt, errText); err != nil {
		a.notify("保存执行状态失败："+err.Error(), true)
	}
	row.ExecState = state
	row.ExecAttempt = attempt
	row.ExecError = errText
	c.touchItems()
	a.mirrorActive(c)
}
