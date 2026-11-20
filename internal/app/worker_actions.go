package app

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
	"jijm/internal/remote"
)

// The run card's controls are the person's explicit actions on a worker:
// send a message, interrupt a turn, kill, remove a finished terminal, or
// open its terminal. Nothing here approves a worker's own permission
// question: a blocked program stays blocked until the person reads it and
// answers (docs/architecture.md 5.3, 9.4).

// workerAPI is the hc surface the run card's controls use. *hc.Client
// implements it; a test installs a fake through App.hcWorker.
type workerAPI interface {
	Send(ctx context.Context, address, text string, force bool) (hc.SendResult, error)
	Keys(ctx context.Context, address string, keys ...string) (hc.KeysResult, error)
	Interrupt(ctx context.Context, address string) (hc.InterruptResult, error)
	Kill(ctx context.Context, address string) (hc.Terminal, error)
	Rm(ctx context.Context, address string) (hc.RemoveResult, error)
	List(ctx context.Context) (hc.ListResult, error)
}

// workerSendState is the send-message popup. text is persistent so the
// TextArea edits the same value across frames; seq invalidates a reply
// from a popup the person already closed or pointed at another run.
type workerSendState struct {
	open     bool
	seq      int
	runID    string
	terminal string
	name     string
	text     string
	err      string
	busy     bool
}

// workerConfirmState is the one kill/rm awaiting confirmation.
type workerConfirmState struct {
	runID string
	kind  string // kill / rm
}

// workerLine is an action's outcome for one run. isErr says the text is a
// failure and must stay visible until another action replaces it.
type workerLine struct {
	text  string
	isErr bool
}

// workerState is the run card's control state. It lives on the UI thread.
type workerState struct {
	send    workerSendState
	busy    map[string]bool
	lines   map[string]workerLine
	confirm workerConfirmState
}

// workerRPC returns the hc client the controls call, or nil when hc is
// absent. The test seam wins over a.hc.
func (a *App) workerRPC() workerAPI {
	if a.hcWorker != nil {
		return a.hcWorker
	}
	if a.hc == nil {
		return nil
	}
	return a.hc
}

func (a *App) workerBusy(id string) bool {
	return a.worker.busy[id]
}

// beginWorkerAction guards one in-flight call per run.
func (a *App) beginWorkerAction(id string) bool {
	if a.worker.busy == nil {
		a.worker.busy = make(map[string]bool)
	}
	if a.worker.busy[id] {
		return false
	}
	a.worker.busy[id] = true
	return true
}

func (a *App) endWorkerAction(id string) {
	delete(a.worker.busy, id)
}

func (a *App) setWorkerLine(id, text string, isErr bool) {
	if a.worker.lines == nil {
		a.worker.lines = make(map[string]workerLine)
	}
	a.worker.lines[id] = workerLine{text: text, isErr: isErr}
}

func (a *App) clearWorkerLine(id string) {
	delete(a.worker.lines, id)
}

func (a *App) workerLine(id string) (workerLine, bool) {
	line, ok := a.worker.lines[id]
	return line, ok
}

// workerUnavailable reports a missing hc instead of leaving the click
// without an answer.
func (a *App) workerUnavailable(id string) {
	text := "hc 未连接"
	a.setWorkerLine(id, text, true)
	a.notify(text, true)
}

// openWorkerSend points the send popup at one run.
func (a *App) openWorkerSend(r Run) {
	s := &a.worker.send
	s.seq++
	s.open = true
	s.runID = r.ID
	s.terminal = r.Terminal
	s.name = r.Title()
	s.text = ""
	s.err = ""
	s.busy = false
}

// cancelWorkerSend closes the popup and drops what was typed. It does not
// clear the in-flight lock: the Send RPC is still outstanding, so kill/rm/
// interrupt must stay refused until it answers. The seq bump discards the
// reply from the popup the person already closed.
func (a *App) cancelWorkerSend() {
	s := &a.worker.send
	s.seq++
	s.open = false
	s.runID = ""
	s.terminal = ""
	s.name = ""
	s.text = ""
	s.err = ""
}

// sendWorkerMessage sends the popup's text with force=false. A blocked
// program is never forced: hc's refusal is shown exactly as it came. The
// send takes the run's busy lock so no other control races it.
func (a *App) sendWorkerMessage() {
	s := &a.worker.send
	if !s.open || s.busy {
		return
	}
	text := strings.TrimSpace(s.text)
	if text == "" {
		return
	}
	ops := a.workerRPC()
	if ops == nil {
		s.err = "hc 未连接"
		a.workerUnavailable(s.runID)
		return
	}
	seq, runID, address := s.seq, s.runID, s.terminal
	if !a.beginWorkerAction(runID) {
		return
	}
	s.busy = true
	s.err = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
		defer cancel()
		_, err := ops.Send(ctx, address, text, false)
		a.submit(func() { a.finishWorkerSend(seq, runID, address, err) })
	}()
}

func (a *App) finishWorkerSend(seq int, runID, address string, err error) {
	// The lock is released as soon as the RPC answers, even when the
	// popup was closed with Escape while it was outstanding.
	a.endWorkerAction(runID)
	if err != nil {
		// The text is hc's own words, not a translation: a blocked reply
		// must stay readable and actionable.
		msg := err.Error()
		a.setWorkerLine(runID, msg, true)
		a.notify("发送失败："+msg, true)
	} else {
		a.clearWorkerLine(runID)
		a.notify("消息已发送", false)
	}
	a.reconcileRuns()

	s := &a.worker.send
	if s.seq != seq {
		return
	}
	s.busy = false
	if err != nil {
		s.err = err.Error()
		return
	}
	s.open = false
	s.text = ""
	s.err = ""
	a.readLater(address, 0)
}

// interruptRun stops a run's current turn (terminal.interrupt, not a
// kill) and reports hc's outcome.
func (a *App) interruptRun(r Run) {
	if r.State != "live" {
		return
	}
	ops := a.workerRPC()
	if ops == nil {
		a.workerUnavailable(r.ID)
		return
	}
	if !a.beginWorkerAction(r.ID) {
		return
	}
	runID, address := r.ID, r.Terminal
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
		defer cancel()
		result, err := ops.Interrupt(ctx, address)
		a.submit(func() { a.finishInterruptRun(runID, address, result, err) })
	}()
}

func (a *App) finishInterruptRun(runID, address string, result hc.InterruptResult, err error) {
	a.endWorkerAction(runID)
	switch {
	case err != nil:
		msg := err.Error()
		a.setWorkerLine(runID, msg, true)
		a.notify("中断失败："+msg, true)
		a.mobileNotice("中断失败："+msg, true)
	case result.Outcome == "still_working":
		a.setWorkerLine(runID, "中断结果："+result.Outcome, true)
		a.notify("仍在运行", true)
		a.mobileNotice("仍在运行", true)
	default:
		a.setWorkerLine(runID, "中断结果："+result.Outcome, false)
		a.notify("中断结果："+result.Outcome, false)
	}
	a.readLater(address, 0)
	a.reconcileRuns()
}

// pressRunKeys types named keys into one run's terminal, as a person at
// the keyboard would. It returns why the press could not be scheduled;
// the desktop buttons ignore the value because workerUnavailable already
// reports the missing hc, while the mobile path answers the phone with it.
func (a *App) pressRunKeys(r Run, keys ...string) error {
	if r.State != "live" {
		return remote.ErrUnknownRun
	}
	ops := a.workerRPC()
	if ops == nil {
		a.workerUnavailable(r.ID)
		return remote.ErrNotReady
	}
	if !a.beginWorkerAction(r.ID) {
		return remote.ErrBusy
	}
	runID, address := r.ID, r.Terminal
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
		defer cancel()
		_, err := ops.Keys(ctx, address, keys...)
		a.submit(func() { a.finishRunKeys(runID, address, err) })
	}()
	return nil
}

// SendRunKeys is the phone's shortcut path: it types named keys into a live
// run exactly like the run card's Enter and Esc buttons. The remote server
// validates the names and the list length before this is called.
func (a *App) SendRunKeys(runID string, keys []string) error {
	r, ok := a.runByID(strings.TrimSpace(runID))
	if !ok || r.State != "live" {
		return remote.ErrUnknownRun
	}
	return a.pressRunKeys(r, keys...)
}

func (a *App) finishRunKeys(runID, address string, err error) {
	a.endWorkerAction(runID)
	if err != nil {
		msg := err.Error()
		a.setWorkerLine(runID, msg, true)
		a.notify("按键失败："+msg, true)
	} else {
		a.clearWorkerLine(runID)
	}
	a.readLater(address, 0)
	a.reconcileRuns()
}

// requestRunKill opens the kill confirmation for a live run.
func (a *App) requestRunKill(r Run) {
	if r.State != "live" || a.workerBusy(r.ID) {
		return
	}
	a.worker.confirm = workerConfirmState{runID: r.ID, kind: "kill"}
}

// requestRunRm opens the remove confirmation. A live run cannot be
// removed; the card disables the button and says why.
func (a *App) requestRunRm(r Run) {
	if r.State == "live" || a.workerBusy(r.ID) {
		return
	}
	a.worker.confirm = workerConfirmState{runID: r.ID, kind: "rm"}
}

func (a *App) cancelRunConfirm() {
	a.worker.confirm = workerConfirmState{}
}

// confirmRunAction runs the kill/rm the person confirmed.
func (a *App) confirmRunAction() {
	c := a.worker.confirm
	a.worker.confirm = workerConfirmState{}
	r, ok := a.runByID(c.runID)
	if !ok {
		text := "worker 已不在列表"
		a.setWorkerLine(c.runID, text, true)
		a.notify(text, true)
		return
	}
	switch c.kind {
	case "kill":
		a.killRun(r)
	case "rm":
		a.rmRun(r)
	}
}

// killRun ends a live run's program (terminal.kill). It is only reachable
// through the confirmation.
func (a *App) killRun(r Run) {
	if r.State != "live" {
		// The run left live between the confirmation and the click; say
		// so instead of dropping the click silently.
		text := "worker 已不在运行"
		a.setWorkerLine(r.ID, text, false)
		a.notify(text, false)
		return
	}
	ops := a.workerRPC()
	if ops == nil {
		a.workerUnavailable(r.ID)
		return
	}
	if !a.beginWorkerAction(r.ID) {
		return
	}
	runID, address := r.ID, r.Terminal
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
		defer cancel()
		term, err := ops.Kill(ctx, address)
		a.submit(func() { a.finishKillRun(runID, address, term, err) })
	}()
}

func (a *App) finishKillRun(runID, address string, term hc.Terminal, err error) {
	a.endWorkerAction(runID)
	if err != nil {
		msg := err.Error()
		a.setWorkerLine(runID, msg, true)
		a.notify("结束失败："+msg, true)
	} else {
		state := strings.TrimSpace(term.State)
		if state == "" {
			state = "finished"
		}
		text := "已结束：" + state
		a.setWorkerLine(runID, text, false)
		a.notify(text, false)
	}
	a.readLater(address, 0)
	a.reconcileRuns()
}

// rmRun removes a finished terminal (terminal.rm). It is only reachable
// through the confirmation, and never for a live run.
func (a *App) rmRun(r Run) {
	if r.State == "live" {
		// The run came back live between the confirmation and the click;
		// it cannot be removed while it is running.
		text := "worker 仍在运行，先结束再移除"
		a.setWorkerLine(r.ID, text, true)
		a.notify(text, true)
		return
	}
	ops := a.workerRPC()
	if ops == nil {
		a.workerUnavailable(r.ID)
		return
	}
	if !a.beginWorkerAction(r.ID) {
		return
	}
	runID, address := r.ID, r.Terminal
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
		defer cancel()
		removed, err := ops.Rm(ctx, address)
		a.submit(func() { a.finishRmRun(runID, removed, err) })
	}()
}

func (a *App) finishRmRun(runID string, removed hc.RemoveResult, err error) {
	a.endWorkerAction(runID)
	if err != nil {
		msg := err.Error()
		a.setWorkerLine(runID, msg, true)
		a.notify("移除失败："+msg, true)
	} else {
		a.clearWorkerLine(runID)
		a.notify("已移除 "+removed.Removed, false)
	}
	a.reconcileRuns()
}

// openRunTerminal selects the run and opens the Terminal tab on it. The
// tab's own lifecycle attaches the stream.
func (a *App) openRunTerminal(r Run) {
	a.git.open = true
	a.selectRun(r.ID)
	a.selectInspectorTab(inspectorTerminal)
	a.syncTerminalPanel()
}

// reconcileRuns is the run list refresh: terminal.list replaces the
// projection, exactly as the 30s reconcile does. Every control calls it
// once so a card never shows an outcome hc has already left behind.
func (a *App) reconcileRuns() {
	ops := a.workerRPC()
	if ops == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), listTimeout)
		defer cancel()
		result, err := ops.List(ctx)
		a.submit(func() {
			if err != nil {
				a.notify("刷新 run 列表失败："+err.Error(), true)
				return
			}
			// The client that answered may have been replaced by a
			// reconnect, and an event may have moved the projection past
			// this list while the call was in flight. Either way the
			// newer state wins and this snapshot is dropped.
			if a.workerRPC() != ops || result.Seq < a.state.Seq {
				return
			}
			// This is a run-list refresh after a control, not a
			// reconnection: the documents and the notification seed stay
			// as they are.
			a.applySnapshot(hc.Snapshot{
				Seq:       result.Seq,
				Terminals: result.Terminals,
			})
		})
	}()
}

// workerSendView is the send-message popup: the run's identity, an error
// line when hc refused, and a TextArea. Enter sends; Esc cancels.
func (a *App) workerSendView(c *ui.Context) {
	s := &a.worker.send
	if !s.open {
		return
	}
	ui.Modal(c, &s.open, func() {
		dialogBody(c, dialogWidthForm, func() {
			t := c.Theme()
			ui.Icon(c, iconSend).FontSize(18).TextColor(t.Accent).Label("send worker message")
			ui.Text(c, s.name).FontSize(textSize(textInterface, 1)).Bold().SingleLine()
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconTerminal).FontSize(10).TextColor(t.TextMuted)
				ui.Text(c, s.terminal).FontSize(textSize(textCode, 0)).TextColor(t.TextMuted).
					Font("monospace").SingleLine()
			})
			if s.err != "" {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Danger).Tooltip(s.err)
					ui.Text(c, s.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
						Selectable().Tooltip(s.err)
				})
			}
			in := ui.TextArea(c, &s.text).Lines(2, 6).Grow(1).
				Label("worker message").AutoFocus()
			in.OnTextKey(func(k ui.TextKey) bool {
				switch {
				case k.Key == ui.KeyEnter && k.Mods == 0:
					if !s.busy {
						a.sendWorkerMessage()
					}
					return true
				case k.Key == ui.KeyEscape:
					a.cancelWorkerSend()
					return true
				}
				return false
			})
			ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
				iconButton(c, iconEsc, "cancel worker message", "取消", false,
					a.cancelWorkerSend)
				iconButton(c, iconSend, "send worker message now", "发送",
					s.busy || strings.TrimSpace(s.text) == "", a.sendWorkerMessage)
			})
		})
	})
	if !s.open {
		// The popup may be dismissed by its backdrop or Escape before the
		// popup's own buttons see the click; clear the leftover state.
		s.runID = ""
		s.terminal = ""
		s.name = ""
		s.text = ""
		s.err = ""
		s.busy = false
	}
}

// runActionLine is a card's last action outcome: an error stays red until
// another action replaces it, and the full text is the tooltip.
func (a *App) runActionLine(c *ui.Context, line workerLine) {
	t := c.Theme()
	color, ic := t.TextMuted, iconDot
	if line.isErr {
		color, ic = t.Danger, iconAlert
	}
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, ic).FontSize(10).TextColor(color).Tooltip(line.text)
		ui.Text(c, line.text).FontSize(textSize(textInterface, 0)).TextColor(color).
			SingleLine().Tooltip(line.text)
	})
}

// runConfirmRow is the inline confirmation for kill/rm in the shared
// destructive treatment: the warning glyph says which action, the address
// is the data, and a neutral cancel takes the initial focus before the
// filled danger action.
func (a *App) runConfirmRow(c *ui.Context, r Run) {
	t := c.Theme()
	kind := a.worker.confirm.kind
	ic, tip, action := iconPower, "结束 worker 的当前进程", "结束"
	if kind == "rm" {
		ic, tip, action = iconTrash, "移除已结束 worker 的终端记录", "移除"
	}
	ui.Row(c).FillWidth().Padding(4, 0, 0, 0).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, ic).FontSize(11).TextColor(t.Warning).Tooltip(tip)
		ui.Text(c, r.Terminal).FontSize(textSize(textCode, 0)).TextColor(t.TextMuted).
			Font("monospace").SingleLine().Grow(1).MinWidth(0)
		actionButton(c, actionNeutral, "取消", "cancel worker action", "保留 worker", false,
			a.cancelRunConfirm).AutoFocus()
		actionButton(c, actionDanger, action, "confirm worker action", tip, false,
			a.confirmRunAction)
	})
}
