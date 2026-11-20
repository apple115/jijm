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

// terminalWorkspaceView is the wide body: the primary surface takes the
// rest, and a fixed companion sits below a thin divider and its own quiet
// header.
func (a *App) terminalWorkspaceView(c *ui.Context) {
	w := &a.terminalWorkspace
	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c.Key("primary-terminal")).Label("primary terminal pane").
			Grow(1).MinHeight(0).Clip().Children(func() { a.terminalPaneView(c, &a.terminal) })
		if w.secondID != "" {
			terminalPaneDivider(c)
			a.terminalSecondaryHeader(c)
			ui.Column(c.Key("secondary-terminal")).Label("secondary terminal pane").
				Height(terminalSecondaryHeight).Shrink(0).Clip().
				Children(func() { a.terminalPaneView(c, &w.second) })
		}
	})
}

// terminalSecondaryHeader is the companion's quiet 30px label: who runs
// there, its address, and the same lock, refresh and close actions.
func (a *App) terminalSecondaryHeader(c *ui.Context) {
	t := c.Theme()
	st := &a.terminalWorkspace.second
	title := st.address
	if r, ok := terminalRunByID(a.terminalWorkspaceRuns(), a.terminalWorkspace.secondID); ok {
		title = r.Title()
	}
	ui.Row(c).Label("secondary terminal header").Gap(7).Height(terminalSecondaryHeadHeight).Padding(0, 14).
		AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconBot).FontSize(12).TextColor(t.TextMuted)
		if title != "" {
			ui.Text(c, title).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().MaxWidth(180)
		}
		if st.address != "" {
			terminalChip(c, st.address)
		}
		a.terminalStatusGlyph(c, st)
		ui.Spacer(c)
		a.terminalLockButton(c, st)
		iconButton(c, iconRefresh, "refresh secondary terminal", "重新连接此终端", false,
			func() { a.retryTerminalFor(st) })
		iconButton(c, iconEsc, "close secondary terminal", "断开此视图；worker 继续运行", false,
			func() { a.closeTerminalPane(st) })
	})
}

// terminalPaneDivider is the soft 6px seam between the two streams.
func terminalPaneDivider(c *ui.Context) {
	t := c.Theme()
	ui.Box(c).Label("terminal divider").Height(terminalDividerHeight).Shrink(0).FillWidth().
		Background(t.Surface).BorderWidth(0.5, 0, 0.5, 0).BorderColor(t.Border).
		Center().Children(func() {
		ui.Box(c).Width(24).Height(2).Radius(1).Background(t.Border)
	})
}
