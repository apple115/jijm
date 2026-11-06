package app

import (
	"strings"

	"github.com/egoist/mygo/ui"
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

func (a *App) terminalWorkspaceRuns() []Run {
	project, hasProject := a.chatProject()
	var runs []Run
	seen := make(map[string]bool)
	for _, r := range a.runs {
		belongs := r.ChatID != "" && r.ChatID == a.activeChatID
		if hasProject && r.Project == project.ID {
			belongs = true
		}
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

func (a *App) setTerminalWorkspaceWide(wide bool) {
	if a.terminalWorkspace.wide == wide {
		return
	}
	a.terminalWorkspace.wide = wide
	a.syncTerminalWorkspace()
}

func (a *App) chooseTerminalCompanion(r Run) {
	w := &a.terminalWorkspace
	w.secondID = r.ID
	w.focus = &w.second
	a.syncTerminalWorkspace()
}

func (a *App) closeTerminalPane(t *terminalPanelState) {
	if t == &a.terminal {
		a.toggleGitPanel()
		return
	}
	a.stopTerminalFor(t)
	a.terminalWorkspace.secondID = ""
	a.terminalWorkspace.focus = &a.terminal
}

func (a *App) terminalWorkspaceView(c *ui.Context) {
	w := &a.terminalWorkspace
	runs := a.terminalWorkspaceRuns()
	ui.ScrollHorizontal(c).Label("worker terminal switcher").Height(40).Shrink(0).Children(func() {
		for _, r := range runs {
			ui.Row(c.Key("worker:" + r.ID)).Gap(2).AlignItems(ui.Center).Children(func() {
				color := c.Theme().TextMuted
				if a.terminal.runID == r.ID {
					color = c.Theme().Accent
				}
				b := ui.ButtonBase(c).Label("select terminal " + r.ID).Padding(6).Tooltip(r.Terminal).Children(func() {
					ui.Text(c, r.Title()).FontSize(12).SingleLine().TextColor(color)
				})
				if b.Clicked() {
					if w.secondID == r.ID {
						a.closeTerminalPane(&w.second)
					}
					a.selectRun(r.ID)
					w.focus = &a.terminal
				}
				iconButton(c, iconPlus, "pair terminal "+r.ID, "在下方打开；最多两个连接", r.Terminal == a.terminal.address, func() { a.chooseTerminalCompanion(r) })
			})
		}
	})
	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c.Key("primary-terminal")).Label("primary terminal pane").Grow(1).MinHeight(0).Clip().Children(func() { a.terminalPaneView(c, &a.terminal) })
		if w.secondID != "" {
			hairline(c, c.Theme().Border, false)
			ui.Column(c.Key("secondary-terminal")).Label("secondary terminal pane").Grow(1).MinHeight(0).Clip().Children(func() { a.terminalPaneView(c, &w.second) })
		}
	})
}
