package remote

import (
	"jijm/internal/core"
	"strings"
)

// shellRunID keys the host's personal shell in the attachment map. An empty
// string names it everywhere else on the wire (a shell.attach carries no run
// id), so the key is the same empty string; this constant exists to make its
// two meanings explicit at the call sites that also handle runs.
const shellRunID = ""

type TerminalSessionBackend = core.TerminalSessionBackend

// TerminalSessions adapts a backend's attachment interfaces to the session
// interface the server drives. It reports false when the backend serves neither
// family, which is how a minimal fixture answers both with unsupported.
func TerminalSessions(backend Backend) (TerminalSessionBackend, bool) {
	shell, _ := backend.(ShellBackend)
	runs, _ := backend.(RunTerminalBackend)
	if shell == nil && runs == nil {
		return nil, false
	}
	return terminalSessions{shell: shell, runs: runs}, true
}

// terminalSessions routes one key space onto the host's two implementations.
// A key is served only by the family that implements it, so a host with one
// family still names the other's absence with its own reason.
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

// terminalAttachRunsOffUI reports whether attaching this family may block. The
// personal shell mirrors the screen the desktop already draws, so its attach
// only touches UI-thread state and must run there. A run's terminal opens an hc
// attach, which is a network round trip, so the connection's read loop keeps
// serving while it is in flight.
func terminalAttachRunsOffUI(runID string) bool { return runID != "" }

// terminalUnsupported recounts why a family cannot be streamed, per family:
// the client shows this text for the tab it was drawing.
func terminalUnsupported(runID string) string {
	if runID == "" {
		return "the host does not stream its shell terminal"
	}
	return "the host does not stream run terminals"
}

// terminalFrameEvent names the event one family's frames travel in. The two
// names are part of the client protocol and stay distinct: a client that only
// knows shell.frame keeps working against a host that also streams runs.
func terminalFrameEvent(runID string) string {
	if runID == "" {
		return "shell.frame"
	}
	return "terminal.frame"
}

// terminalAttachParams decodes one attach request and names the family it
// addresses. The two wire methods validate differently — a terminal.attach
// names a run, a shell.attach names only a size — and each keeps the message it
// always answered with, so a client's error text does not change.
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

// terminalRunID names the attachment a raw/resize/detach request addresses.
// The shell family has no run id on the wire and ignores one if a client sends
// it; a terminal request without one is refused before any backend call.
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
