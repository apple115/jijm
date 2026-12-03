package app

import (
	"strings"
)

// Two visible emulators at most; hidden workers have no attach or scrollback.
type terminalWorkspaceState struct {
	wide        bool
	second      terminalPanelState
	secondID    string
	scope       string
	focus       *terminalPanelState
	attachSlots chan struct{}
}

// terminalWorkspaceRuns is every terminal the Terminal tab may attach: only
// the active chat's own runs, never another chat's even when both sit in the
// same project. Unlabelled runs join only before chats load, matching the
// chat view's routing.
func (a *App) terminalWorkspaceRuns() []Run {
	includeUnlabelled := a.includeUnlabelledRuns(a.active())
	var runs []Run
	seen := make(map[string]bool)
	for _, r := range a.runs {
		belongs := runBelongsToChat(r, a.activeChatID, includeUnlabelled)
		// Older workers without chat labels can still be selected explicitly.
		if r.ChatID == "" && r.Project == "" && r.ID == a.selectedRun {
			belongs = true
		}
		if !belongs || strings.TrimSpace(r.Terminal) == "" || r.State == "removed" || seen[r.Terminal] {
			continue
		}
		seen[r.Terminal] = true
		runs = append(runs, r)
	}
	return runs
}

func (a *App) terminalTargetFor(t *terminalPanelState) (Run, bool) {
	if t == &a.terminal {
		return a.terminalTarget()
	}
	if !a.terminalWorkspace.wide {
		return Run{}, false
	}
	for _, r := range a.terminalWorkspaceRuns() {
		if r.ID == a.terminalWorkspace.secondID && r.Terminal != a.terminal.address {
			return r, true
		}
	}
	return Run{}, false
}

func (a *App) syncTerminalWorkspace() {
	w := &a.terminalWorkspace
	// A remote chat's terminal lives on its host. The second pane follows
	// the same rule as the primary one and never attaches locally.
	if a.chatIsRemote(a.active()) {
		a.stopTerminalFor(&w.second)
		return
	}
	if a.terminals.panel != nil {
		a.stopTerminalFor(&w.second)
		w.secondID = ""
		return
	}
	project, _ := a.chatProject()
	scope := a.activeChatID + ":" + project.ID
	if w.scope != scope {
		a.stopTerminalFor(&w.second)
		w.scope, w.secondID = scope, ""
	}
	if !w.wide || !a.git.open || a.inspector.tab != inspectorTerminal {
		a.stopTerminalFor(&w.second)
		return
	}
	r, ok := a.terminalTargetFor(&w.second)
	if !ok {
		a.stopTerminalFor(&w.second)
		w.secondID = ""
		return
	}
	if w.second.runID != r.ID || w.second.address != r.Terminal || w.second.phase == terminalIdle {
		a.startTerminalFor(&w.second, r)
	}
}
