package app

import (
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// Run is the GUI's view of a logical task, built from a terminal's
// jijm.* labels (docs/architecture.md 8.2). It holds plain data only.
type Run struct {
	ID          string // 16-hex value of label jijm.run
	Terminal    string // address, such as t7 or box/t7
	Kind        string // claude / codex / pi
	Project     string // 8-hex value of label jijm.project, or ""
	ChatID      string // 8-hex value of label jijm.chat, or ""
	Host        string // "" = this machine
	Name        string // terminal name or title, for display
	Cwd         string
	State       string // live / finished / lost / removed
	Status      string // OSC 7501 state, or unknown when not reported
	StatusKind  string // blocked only: permission / question / auth
	StatusMsg   string // the program's own words
	StatusApp   string
	StatusTitle string
	Progress    *uint8 // 0..100 when the program reports one
	Turn        uint64
	CreatedMS   uint64
	FinishedMS  uint64
}

// Title is what the sidebar calls the run.
func (r Run) Title() string {
	if r.Name != "" {
		return r.Name
	}
	return r.ID
}

// sidebarRunRank puts the runs that need a person first, then the ones
// still working, then everything else.
func sidebarRunRank(r Run) int {
	switch r.Status {
	case "blocked":
		return 0
	case "working":
		return 1
	default:
		return 2
	}
}

// sidebarRuns is the Runs section's order: blocked first, working next,
// then the rest, newest first within each rank. The caller's list is not
// reordered.
func sidebarRuns(runs []Run) []Run {
	out := append([]Run(nil), runs...)
	sort.SliceStable(out, func(i, j int) bool {
		if left, right := sidebarRunRank(out[i]), sidebarRunRank(out[j]); left != right {
			return left < right
		}
		return out[i].CreatedMS > out[j].CreatedMS
	})
	return out
}

// runsFrom projects the terminal state into runs: only terminals with a
// jijm.run label belong to the Runs list (docs/architecture.md 5.1).
func runsFrom(s hc.State) []Run {
	byID := make(map[string]Run)
	for _, addr := range s.Addresses() {
		t := s.Terminals[addr]
		// The person's own terminals are not runs: they stay out of the
		// sidebar's run rows, the run cards and the notifications. A
		// terminal an earlier build started as a chat shell is one of them.
		if t.Labels[terminalLabel] == "1" || t.Labels[shellLabel] == "1" {
			continue
		}
		id := strings.TrimSpace(t.Labels["jijm.run"])
		if id == "" {
			continue
		}
		run := Run{
			ID:          id,
			Terminal:    t.Address,
			Kind:        t.Labels["jijm.kind"],
			Project:     strings.TrimSpace(t.Labels["jijm.project"]),
			ChatID:      strings.TrimSpace(t.Labels["jijm.chat"]),
			Host:        hostOf(t.Address),
			Name:        displayName(t),
			Cwd:         t.Cwd,
			State:       t.State,
			Status:      terminalStatus(t),
			StatusKind:  statusField(t, func(s *hc.Status) string { return s.Kind }),
			StatusMsg:   statusField(t, func(s *hc.Status) string { return s.Msg }),
			StatusApp:   statusField(t, func(s *hc.Status) string { return s.App }),
			StatusTitle: statusField(t, func(s *hc.Status) string { return s.Title }),
			Turn:        t.Turn,
			CreatedMS:   t.CreatedMS,
		}
		if t.FinishedMS != nil {
			run.FinishedMS = *t.FinishedMS
		}
		if t.Status != nil {
			run.Progress = t.Status.Progress
		}
		prev, ok := byID[id]
		if ok && !preferRun(run, prev) {
			continue
		}
		byID[id] = run
	}

	runs := make([]Run, 0, len(byID))
	for _, r := range byID {
		runs = append(runs, r)
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].CreatedMS != runs[j].CreatedMS {
			return runs[i].CreatedMS < runs[j].CreatedMS
		}
		return runs[i].Terminal < runs[j].Terminal
	})
	return runs
}

// preferRun keeps the live terminal when one run id appears twice, and
// otherwise the first address in order.
func preferRun(next, prev Run) bool {
	if next.State == "live" && prev.State != "live" {
		return true
	}
	if next.State != "live" && prev.State == "live" {
		return false
	}
	return next.Terminal < prev.Terminal
}

func hostOf(address string) string {
	host, _, ok := strings.Cut(address, "/")
	if !ok {
		return ""
	}
	return host
}

func displayName(t hc.Terminal) string {
	if t.Name != nil && strings.TrimSpace(*t.Name) != "" {
		return strings.TrimSpace(*t.Name)
	}
	if strings.TrimSpace(t.Title) != "" {
		return strings.TrimSpace(t.Title)
	}
	return ""
}

// terminalStatus never guesses: without an OSC 7501 report the state is
// unknown (docs/architecture.md 9.1, ADR 11).
func terminalStatus(t hc.Terminal) string {
	switch t.State {
	case "finished", "lost", "removed":
		return t.State
	}
	if !t.Reported {
		return "unknown"
	}
	if t.Status != nil && t.Status.State != "" {
		return t.Status.State
	}
	return "unknown"
}

func statusField(t hc.Terminal, fn func(*hc.Status) string) string {
	if t.Status == nil || !t.Reported {
		return ""
	}
	return strings.TrimSpace(fn(t.Status))
}

// age is the run card's relative timestamp: the compact age of the run,
// empty when the terminal reported no creation time.
func (r Run) age(now time.Time) string {
	if r.CreatedMS == 0 {
		return ""
	}
	return relativeTime(int64(r.CreatedMS/1000), now)
}

// ageTip is the absolute time behind age, so resting on the timestamp
// shows when the run started and, once finished, when it ended.
func (r Run) ageTip() string {
	if r.CreatedMS == 0 {
		return ""
	}
	tip := "创建于 " + formatRunTime(r.CreatedMS)
	if r.FinishedMS != 0 {
		tip += " · 结束于 " + formatRunTime(r.FinishedMS)
	}
	return tip
}

func formatRunTime(ms uint64) string {
	return time.UnixMilli(int64(ms)).Local().Format("2006-01-02 15:04:05")
}

// runAgeLabel draws the run card's relative age, with the absolute time in
// its tooltip. A run whose terminal reported no creation time draws
// nothing rather than inventing a date.
func runAgeLabel(c *ui.Context, r Run, now time.Time) {
	age := r.age(now)
	if age == "" {
		return
	}
	ui.Text(c, age).FontSize(textSize(textInterface, -1)).TextColor(c.Theme().TextMuted).Shrink(0).
		Label("run age " + r.ID).Tooltip(r.ageTip())
}

// runActionButton is a run control as a quiet glyph. The tooltip sits on
// an enabled wrapper, so it stays readable while the button is disabled.
func runActionButton(c *ui.Context, ic *ui.SVG, label, tip, reason string, disabled bool, fn func()) ui.Element {
	t := c.Theme()
	shown := tip
	if disabled && reason != "" {
		shown = tip + "：" + reason
	}
	var row ui.Element
	row = ui.Row(c).AlignItems(ui.Center).Shrink(0).Tooltip(shown).Children(func() {
		b := ui.ButtonBase(c).Padding(5).Radius(6).Label(label).Children(func() {
			ui.Icon(c, ic).FontSize(13).TextColor(t.TextMuted)
		})
		if disabled {
			b.Disabled(true).Opacity(0.35)
		} else if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() && !disabled {
			fn()
		}
	})
	return row
}

// runActionRow draws the run card's person controls: the three frequent
// actions stay visible as icons, and the rest wait in a More menu. Kill
// and remove are the menu's last group, after a separator, and still open
// the existing confirmation row before anything happens. runActions in
// view.go is the call site.
func (a *App) runActionRow(c *ui.Context, r Run) {
	t := c.Theme()
	ops := a.workerRPC()
	live := r.State == "live" && ops != nil
	busy := a.workerBusy(r.ID)

	reason := ""
	switch {
	case ops == nil:
		reason = "hc 未连接"
	case busy:
		reason = "上一个操作还在进行"
	case !live:
		reason = "worker 不在运行"
	}

	ui.Row(c).Gap(4).Padding(2, 0, 0, 0).Children(func() {
		runActionButton(c, iconRefresh, "refresh worker screen", "读取屏幕", reason, ops == nil, func() {
			delete(a.readKeys, r.ID)
			a.readLater(r.Terminal, readLines(r))
		})
		runActionButton(c, iconSend, "send worker message", "发送消息", reason, !live || busy,
			func() { a.openWorkerSend(r) })
		runActionButton(c, iconStop, "interrupt worker", "中断 worker 当前任务", reason, !live || busy,
			func() { a.interruptRun(r) })

		more := ui.ButtonBase(c).Padding(5).Radius(6).
			Label("more worker actions").Tooltip("更多操作")
		more.Children(func() {
			ui.Text(c, "…").FontSize(textSize(textInterface, 2)).TextColor(t.TextMuted)
		})
		if more.Hovered() {
			more.Background(t.SurfaceHover)
		}
		more.Menu(func(m *ui.Menu) {
			if m.Item("读取屏幕").Disabled(ops == nil).Chosen() {
				delete(a.readKeys, r.ID)
				a.readLater(r.Terminal, readLines(r))
			}
			if m.Item("打开终端").Disabled(ops == nil).Chosen() {
				a.openRunTerminal(r)
			}
			if m.Item("发送 Enter").Disabled(!live || busy).Chosen() {
				a.pressRunKeys(r, "enter")
			}
			if m.Item("发送 Esc").Disabled(!live || busy).Chosen() {
				a.pressRunKeys(r, "esc")
			}
			m.Separator()
			if m.Item("结束 worker…").Disabled(!live || busy).Chosen() {
				a.requestRunKill(r)
			}
			// A native menu cannot show a tooltip, so the label says why
			// remove is unavailable before the item is chosen.
			rmLabel := "移除 worker…"
			switch {
			case live:
				rmLabel = "移除 worker（先结束）"
			case ops == nil:
				rmLabel = "移除 worker（hc 未连接）"
			}
			if m.Item(rmLabel).Disabled(live || ops == nil || busy).Chosen() {
				a.requestRunRm(r)
			}
		})
	})

	if a.worker.confirm.runID == r.ID {
		a.runConfirmRow(c, r)
	}
	if line, ok := a.workerLine(r.ID); ok {
		a.runActionLine(c, line)
	}
}
