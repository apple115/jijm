package remote

import (
	"fmt"
	"sort"
	"time"
)

const maxRunKeys = 8

var runKeyAllowlist = map[string]bool{
	"enter":  true,
	"esc":    true,
	"tab":    true,
	"up":     true,
	"down":   true,
	"left":   true,
	"right":  true,
	"ctrl+a": true,
	"ctrl+c": true,
	"ctrl+d": true,
	"ctrl+e": true,
	"ctrl+k": true,
	"ctrl+l": true,
	"ctrl+r": true,
	"ctrl+u": true,
	"ctrl+w": true,
	"ctrl+z": true,
}

func validRunKeys(keys []string) bool {
	if len(keys) < 1 || len(keys) > maxRunKeys {
		return false
	}
	for _, key := range keys {
		if !runKeyAllowlist[key] {
			return false
		}
	}
	return true
}

func validShellSize(cols, rows int) bool {
	if cols == 0 && rows == 0 {
		return true
	}
	return cols > 0 && cols <= MaxShellCols && rows > 0 && rows <= MaxShellRows
}

func (c *conn) setRun(runID string, now time.Time) {
	c.mu.Lock()
	c.runID = runID
	c.lastTerminalAt = now.Add(-terminalPushInterval)
	c.lastTerminalText = ""
	c.mu.Unlock()
}

func (c *conn) clearRun() {
	c.mu.Lock()
	c.runID = ""
	c.mu.Unlock()
}

func shellStatusSig(status ShellStatusResult) string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%t",
		status.State, status.Status, status.Host, status.Cwd, status.Running)
}

func (c *conn) setShellWatch(shell ShellTextResult) {
	c.mu.Lock()
	c.shellWatched = true
	c.lastShellAt = time.Now()
	c.lastShellSig = shellStatusSig(shell.ShellStatusResult)
	c.lastShellText = shell.Text
	c.mu.Unlock()
}

func (c *conn) clearShellWatch() {
	c.mu.Lock()
	c.shellWatched = false
	c.lastShellSig = ""
	c.lastShellText = ""
	c.mu.Unlock()
}

func (c *conn) respondTerminalAttach(id int64, runID string, result ShellAttachResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.termAttached == nil {
		c.termAttached = make(map[string]*terminalAttachment)
	}
	c.respond(id, result)
	c.termAttached[runID] = &terminalAttachment{runID: runID}
}

func (c *conn) clearTerminalAttach(runID string) {
	c.mu.Lock()
	delete(c.termAttached, runID)
	c.mu.Unlock()
}

func (c *conn) terminalAttachment(runID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.termAttached[runID]
	return ok
}

func (c *conn) dueTerminalAttachments(now time.Time) []*terminalAttachment {
	c.mu.Lock()
	defer c.mu.Unlock()
	due := make([]*terminalAttachment, 0, len(c.termAttached))
	for _, attachment := range c.termAttached {
		if now.Sub(attachment.lastFrameAt) >= shellFrameInterval {
			attachment.lastFrameAt = now
			due = append(due, attachment)
		}
	}
	sort.Slice(due, func(i, j int) bool { return due[i].runID < due[j].runID })
	return due
}

func (c *conn) takeTerminalAttachments() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	keys := make([]string, 0, len(c.termAttached))
	for runID := range c.termAttached {
		keys = append(keys, runID)
	}
	c.termAttached = make(map[string]*terminalAttachment)
	sort.Strings(keys)
	return keys
}

func (s *Server) releaseTerminalAttach(c *conn, sessions TerminalSessionBackend) {
	keys := c.takeTerminalAttachments()
	if sessions == nil {
		return
	}
	for _, runID := range keys {
		runID := runID
		if !sessions.Serves(runID) {
			continue
		}
		s.post(func() { sessions.Detach(c.id, runID) })
	}
}

func (c *conn) pushTerminalFrame(runID string, frame ShellFrame) {
	event := terminalFrameEvent(runID)
	closed := frame.Closed
	frame.Closed = false
	first := true
	for len(frame.Data) > 0 {
		n := min(len(frame.Data), MaxShellFrameBytes)
		part := ShellFrame{Data: frame.Data[:n], AtMS: frame.AtMS, RunID: runID}
		if first {
			part.Cols, part.Rows = frame.Cols, frame.Rows
			first = false
		}
		frame.Data = frame.Data[n:]
		if len(frame.Data) == 0 && closed {
			part.Closed = true
			part.ExitCode = frame.ExitCode
			part.Error = frame.Error
		}
		c.pushEvent(event, part)
	}
	if !closed {
		return
	}
	if !first {
		return
	}

	c.pushEvent(event, ShellFrame{
		RunID: runID, Closed: true, ExitCode: frame.ExitCode,
		Error: frame.Error, AtMS: frame.AtMS,
	})
}

func (c *conn) handleTerminalRPC(req request) bool {
	s := c.srv
	switch req.Method {
	case "run.interrupt":
		var params struct {
			RunID string `json:"run_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.RunID == "" {
			c.respondError(req.ID, "bad_request", "run_id required")
			return true
		}
		c.runUI(req.ID, func() error { return s.backend.Interrupt(params.RunID) })

	case "terminal.keys":
		var params struct {
			RunID string   `json:"run_id"`
			Keys  []string `json:"keys"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.RunID == "" {
			c.respondError(req.ID, "bad_request", "run_id required")
			return true
		}
		if !validRunKeys(params.Keys) {
			c.respondError(req.ID, "bad_request", "keys must be named terminal keys")
			return true
		}
		var callErr error
		if !s.callUI(func() { callErr = s.backend.SendRunKeys(params.RunID, params.Keys) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return true
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return true
		}
		c.respond(req.ID, map[string]any{})

	case "terminal.watch":
		var params struct {
			RunID string `json:"run_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.RunID == "" {
			c.respondError(req.ID, "bad_request", "run_id required")
			return true
		}
		var text TerminalText
		var callErr error
		if !s.callUI(func() {
			found := false
			for _, run := range s.backend.Snapshot().Runs {
				if run.ID == params.RunID {
					found = true
					break
				}
			}
			if !found {
				callErr = ErrUnknownRun
				return
			}
			s.backend.RequestTerminal(params.RunID)
			text, _ = s.backend.Terminal(params.RunID)
			if text.Address == "" {
				callErr = ErrNotReady
			}
		}) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return true
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return true
		}
		c.setRun(params.RunID, time.Now())
		c.respond(req.ID, map[string]any{"address": text.Address})

	case "terminal.unwatch":
		c.clearRun()
		c.respond(req.ID, map[string]any{})

	case "terminal.attach", "shell.attach":

		runID, params, ok := c.terminalAttachParams(req)
		if !ok {
			return true
		}
		sessions, ok := TerminalSessions(s.backend)
		if !ok || !sessions.Serves(runID) {
			c.respondError(req.ID, "unsupported", terminalUnsupported(runID))
			return true
		}
		attach := func() (ShellAttachResult, error) {
			return sessions.Attach(c.id, runID, params.Cols, params.Rows)
		}
		if terminalAttachRunsOffUI(runID) {

			go func() {
				result, err := attach()
				if err != nil {
					c.respondError(req.ID, errorCode(err), err.Error())
					return
				}
				c.respondTerminalAttach(req.ID, runID, result)
			}()
			return true
		}

		var result ShellAttachResult
		var callErr error
		if !s.callUI(func() { result, callErr = attach() }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return true
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return true
		}
		c.respondTerminalAttach(req.ID, runID, result)

	case "terminal.raw", "shell.raw":
		var params struct {
			RunID string `json:"run_id"`
			Data  []byte `json:"data"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return true
		}
		runID, ok := c.terminalRunID(req, params.RunID)
		if !ok {
			return true
		}
		if len(params.Data) == 0 {
			c.respondError(req.ID, "bad_request", "malformed params")
			return true
		}
		if len(params.Data) > MaxShellRawBytes {
			c.respondError(req.ID, "bad_request", fmt.Sprintf("data exceeds %d KiB", MaxShellRawBytes>>10))
			return true
		}
		sessions, ok := TerminalSessions(s.backend)
		if !ok || !sessions.Serves(runID) {
			c.respondError(req.ID, "unsupported", terminalUnsupported(runID))
			return true
		}
		data := params.Data
		var callErr error
		if !s.callUI(func() { callErr = sessions.Raw(c.id, runID, data) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return true
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return true
		}
		c.respond(req.ID, map[string]any{})

	case "terminal.resize", "shell.resize":
		var params struct {
			RunID string `json:"run_id"`
			Cols  int    `json:"cols"`
			Rows  int    `json:"rows"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return true
		}
		runID, ok := c.terminalRunID(req, params.RunID)
		if !ok {
			return true
		}
		if params.Cols <= 0 || params.Rows <= 0 || params.Cols > MaxShellCols || params.Rows > MaxShellRows {
			c.respondError(req.ID, "bad_request", "cols and rows must be a terminal size")
			return true
		}
		sessions, ok := TerminalSessions(s.backend)
		if !ok || !sessions.Serves(runID) {
			c.respondError(req.ID, "unsupported", terminalUnsupported(runID))
			return true
		}
		cols, rows := params.Cols, params.Rows
		var callErr error
		if !s.callUI(func() { callErr = sessions.Resize(c.id, runID, cols, rows) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return true
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return true
		}
		c.respond(req.ID, map[string]any{})

	case "terminal.detach", "shell.detach":
		var params struct {
			RunID string `json:"run_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return true
		}
		runID, ok := c.terminalRunID(req, params.RunID)
		if !ok {
			return true
		}
		sessions, ok := TerminalSessions(s.backend)
		if !ok || !sessions.Serves(runID) {
			c.respondError(req.ID, "unsupported", terminalUnsupported(runID))
			return true
		}

		c.clearTerminalAttach(runID)
		if !s.callUI(func() { sessions.Detach(c.id, runID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return true
		}
		c.respond(req.ID, map[string]any{})

	case "shell.status":
		var status ShellStatusResult
		if !s.callUI(func() { status = s.backend.ShellState() }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return true
		}
		c.respond(req.ID, status)

	case "shell.start", "shell.restart":
		var status ShellStatusResult
		var callErr error
		if !s.callUI(func() {
			if req.Method == "shell.start" {
				callErr = s.backend.ShellStart()
			} else {
				callErr = s.backend.ShellRestart()
			}
			if callErr == nil {
				status = s.backend.ShellState()
			}
		}) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return true
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return true
		}
		c.respond(req.ID, status)

	case "shell.watch":
		var shell ShellTextResult
		if !s.callUI(func() { shell = s.backend.ShellText() }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return true
		}
		c.setShellWatch(shell)
		c.respond(req.ID, shell)

	case "shell.unwatch":
		c.clearShellWatch()
		c.respond(req.ID, map[string]any{})

	case "shell.input":
		var params struct {
			Text  string `json:"text"`
			Enter bool   `json:"enter"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return true
		}
		if len(params.Text) > MaxShellInputBytes {
			c.respondError(req.ID, "bad_request", fmt.Sprintf("text exceeds %d KiB", MaxShellInputBytes>>10))
			return true
		}
		var callErr error
		if !s.callUI(func() { callErr = s.backend.ShellInput(params.Text, params.Enter) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return true
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return true
		}
		c.respond(req.ID, map[string]any{})

	case "shell.keys":
		var params struct {
			Keys []string `json:"keys"`
		}
		if err := decodeParams(req.Params, &params); err != nil || !validRunKeys(params.Keys) {
			c.respondError(req.ID, "bad_request", "keys must be named terminal keys")
			return true
		}
		var callErr error
		if !s.callUI(func() { callErr = s.backend.ShellKeys(params.Keys) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return true
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return true
		}
		c.respond(req.ID, map[string]any{})

	default:
		return false
	}
	return true
}
