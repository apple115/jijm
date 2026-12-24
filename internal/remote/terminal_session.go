package remote

import (
	"jijm/internal/core"
	"strings"
)

const shellRunID = ""

type TerminalSessionBackend = core.TerminalSessionBackend

func TerminalSessions(backend Backend) (TerminalSessionBackend, bool) {
	shell, _ := backend.(ShellBackend)
	runs, _ := backend.(RunTerminalBackend)
	if shell == nil && runs == nil {
		return nil, false
	}
	return terminalSessions{shell: shell, runs: runs}, true
}

type terminalSessions struct {
	shell ShellBackend
	runs  RunTerminalBackend
}

func (t terminalSessions) Serves(runID string) bool {
	if runID == "" {
		return t.shell != nil
	}
	return t.runs != nil
}

func (t terminalSessions) Attach(connID, runID string, cols, rows int) (ShellAttachResult, error) {
	if runID == "" {
		return t.shell.ShellAttach(connID, cols, rows)
	}
	return t.runs.RunTerminalAttach(connID, runID, cols, rows)
}

func (t terminalSessions) Frame(connID, runID string) (ShellFrame, bool) {
	if runID == "" {
		return t.shell.ShellFrame(connID)
	}
	return t.runs.RunTerminalFrame(connID, runID)
}

func (t terminalSessions) Raw(connID, runID string, data []byte) error {
	if runID == "" {
		return t.shell.ShellRaw(data)
	}
	return t.runs.RunTerminalRaw(connID, runID, data)
}

func (t terminalSessions) Resize(connID, runID string, cols, rows int) error {
	if runID == "" {
		return t.shell.ShellResize(cols, rows)
	}
	return t.runs.RunTerminalResize(connID, runID, cols, rows)
}

func (t terminalSessions) Detach(connID, runID string) {
	if runID == "" {
		t.shell.ShellDetach(connID)
		return
	}
	t.runs.RunTerminalDetach(connID, runID)
}

func terminalAttachRunsOffUI(runID string) bool { return runID != "" }

func terminalUnsupported(runID string) string {
	if runID == "" {
		return "the host does not stream its shell terminal"
	}
	return "the host does not stream run terminals"
}

func terminalFrameEvent(runID string) string {
	if runID == "" {
		return "shell.frame"
	}
	return "terminal.frame"
}

type terminalAttachParams struct {
	RunID string `json:"run_id"`
	Cols  int    `json:"cols"`
	Rows  int    `json:"rows"`
}

func (c *conn) terminalAttachParams(req request) (string, terminalAttachParams, bool) {
	var params terminalAttachParams
	runTerminal := strings.HasPrefix(req.Method, "terminal.")
	err := decodeParams(req.Params, &params)
	if runTerminal {
		if err != nil || params.RunID == "" {
			c.respondError(req.ID, "bad_request", "run_id required")
			return "", params, false
		}
	} else if err != nil {
		c.respondError(req.ID, "bad_request", "cols and rows must be a terminal size")
		return "", params, false
	}
	if !validShellSize(params.Cols, params.Rows) {
		c.respondError(req.ID, "bad_request", "cols and rows must be a terminal size")
		return "", params, false
	}
	if !runTerminal {
		params.RunID = shellRunID
	}
	return params.RunID, params, true
}

func (c *conn) terminalRunID(req request, runID string) (string, bool) {
	if !strings.HasPrefix(req.Method, "terminal.") {
		return shellRunID, true
	}
	if runID == "" {
		c.respondError(req.ID, "bad_request", "run_id required")
		return "", false
	}
	return runID, true
}
