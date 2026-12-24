package app

import (
	"context"
	"strings"

	"jijm/internal/hc"
	"jijm/internal/remote"

	"jijm/internal/i18n"
)

type workerAPI interface {
	Send(ctx context.Context, address, text string, force bool) (hc.SendResult, error)
	Keys(ctx context.Context, address string, keys ...string) (hc.KeysResult, error)
	Interrupt(ctx context.Context, address string) (hc.InterruptResult, error)
	Kill(ctx context.Context, address string) (hc.Terminal, error)
	Rm(ctx context.Context, address string) (hc.RemoveResult, error)
	List(ctx context.Context) (hc.ListResult, error)
	ListByLabels(ctx context.Context, labels map[string]string) (hc.ListResult, error)
}

type workerSendState struct {
	seq      int
	runID    string
	terminal string
	text     string
	err      string
	busy     bool
}

type workerConfirmState struct {
	runID string
	kind  string
}

type workerLine struct {
	text  string
	isErr bool
}

type workerState struct {
	send    workerSendState
	busy    map[string]bool
	lines   map[string]workerLine
	confirm workerConfirmState
}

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

func (a *App) workerUnavailable(id string) {
	text := i18n.T("hc not connected", "hc 未连接")
	a.setWorkerLine(id, text, true)
	a.notify(text, true)
}

func (a *App) openWorkerSend(r Run) {
	s := &a.worker.send
	s.seq++
	s.runID = r.ID
	s.terminal = r.Terminal
	s.text = ""
	s.err = ""
	s.busy = false
	open := a.openCards[r.ID]
	if open == nil {
		open = new(bool)
		a.openCards[r.ID] = open
	}
	*open = true
}

func (a *App) cancelWorkerSend() {
	s := &a.worker.send
	s.seq++
	s.runID = ""
	s.terminal = ""
	s.text = ""
	s.err = ""
}

func (a *App) sendWorkerMessage() {
	s := &a.worker.send
	if s.runID == "" || s.busy {
		return
	}
	text := strings.TrimSpace(s.text)
	if text == "" {
		return
	}
	ops := a.workerRPC()
	if ops == nil {
		s.err = i18n.T("hc not connected", "hc 未连接")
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

	a.endWorkerAction(runID)
	if err != nil {

		msg := err.Error()
		a.setWorkerLine(runID, msg, true)
		a.notify(i18n.T("Send failed: ", "发送失败：")+msg, true)
	} else {
		a.clearWorkerLine(runID)
		a.notify(i18n.T("Message sent", "消息已发送"), false)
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
	s.runID = ""
	s.terminal = ""
	s.text = ""
	s.err = ""
	a.readLater(address, 0)
}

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
		a.notify(i18n.T("Interrupt failed: ", "中断失败：")+msg, true)
	case result.Outcome == "still_working":
		a.setWorkerLine(runID, i18n.T("Interrupt result: ", "中断结果：")+result.Outcome, true)
		a.notify(i18n.T("Still running", "仍在运行"), true)
	default:
		a.setWorkerLine(runID, i18n.T("Interrupt result: ", "中断结果：")+result.Outcome, false)
		a.notify(i18n.T("Interrupt result: ", "中断结果：")+result.Outcome, false)
	}
	a.readLater(address, 0)
	a.reconcileRuns()
}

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

func (a *App) finishRunKeys(runID, address string, err error) {
	a.endWorkerAction(runID)
	if err != nil {
		msg := err.Error()
		a.setWorkerLine(runID, msg, true)
		a.notify(i18n.T("Key send failed: ", "按键失败：")+msg, true)
	} else {
		a.clearWorkerLine(runID)
	}
	a.readLater(address, 0)
	a.reconcileRuns()
}

func (a *App) requestRunKill(r Run) {
	if r.State != "live" || a.workerBusy(r.ID) {
		return
	}
	a.worker.confirm = workerConfirmState{runID: r.ID, kind: "kill"}
}

func (a *App) requestRunRm(r Run) {
	if r.State == "live" || a.workerBusy(r.ID) {
		return
	}
	a.worker.confirm = workerConfirmState{runID: r.ID, kind: "rm"}
}

func (a *App) cancelRunConfirm() {
	a.worker.confirm = workerConfirmState{}
}

func (a *App) confirmRunAction() {
	c := a.worker.confirm
	a.worker.confirm = workerConfirmState{}
	r, ok := a.runByID(c.runID)
	if !ok {
		text := i18n.T("Worker no longer listed", "worker 已不在列表")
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

func (a *App) killRun(r Run) {
	if r.State != "live" {

		text := i18n.T("Worker no longer running", "worker 已不在运行")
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
		a.notify(i18n.T("Stop failed: ", "结束失败：")+msg, true)
	} else {
		state := strings.TrimSpace(term.State)
		if state == "" {
			state = "finished"
		}
		text := i18n.T("Ended: ", "已结束：") + state
		a.setWorkerLine(runID, text, false)
		a.notify(text, false)
	}
	a.readLater(address, 0)
	a.reconcileRuns()
}

func (a *App) rmRun(r Run) {
	if r.State == "live" {

		text := i18n.T("Worker is still running; stop it before removing", "worker 仍在运行，先结束再移除")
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
		a.notify(i18n.T("Remove failed: ", "移除失败：")+msg, true)
	} else {
		a.clearWorkerLine(runID)
		a.notify(i18n.T("Removed ", "已移除 ")+removed.Removed, false)
	}
	a.reconcileRuns()
}

func (a *App) openRunTerminal(r Run) {
	a.selectRun(r.ID)
	a.openChatTerminalDock()
}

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
				a.notify(i18n.T("Failed to refresh run list: ", "刷新 run 列表失败：")+err.Error(), true)
				return
			}

			if a.workerRPC() != ops || result.Seq < a.state.Seq {
				return
			}

			a.applySnapshot(hc.Snapshot{
				Seq:       result.Seq,
				Terminals: result.Terminals,
			})
		})
	}()
}
