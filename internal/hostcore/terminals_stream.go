package hostcore

import (
	"context"
	"errors"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/model"
	"jijm/internal/remote"
)

const terminalAttachTimeout = 10 * time.Second

var _ core.TerminalConnector = (*Terminals)(nil)
var _ remote.ShellBackend = (*Terminals)(nil)
var _ remote.RunTerminalBackend = (*Terminals)(nil)

func (t *Terminals) TerminalAddress(ctx context.Context, target model.ProjectRef) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	address := strings.TrimSpace(target.TerminalAddress)
	if strings.HasPrefix(address, model.ChatTerminalAddressPrefix) {
		address = strings.TrimSpace(strings.TrimPrefix(address, model.ChatTerminalAddressPrefix))
	}
	if address != "" {
		return address, nil
	}
	if runID := strings.TrimSpace(target.RunID); runID != "" {
		r, ok := t.run(runID)
		if !ok || r.Terminal == "" {
			return "", model.ErrTerminalUnavailable
		}
		return r.Terminal, nil
	}
	t.mu.Lock()
	if t.shell.address == "" {
		t.adoptShellLocked()
	}
	address = t.shell.address
	t.mu.Unlock()
	if address == "" {
		return "", model.ErrTerminalUnavailable
	}
	return address, nil
}

func (t *Terminals) AttachTerminal(ctx context.Context, on, address string, cols, rows int) (core.TerminalConn, error) {
	if address == "" || t.attach == nil {
		return nil, model.ErrTerminalUnavailable
	}
	cols, rows = clampSize(cols, rows)
	conn, err := t.attach(ctx, address, model.AttachOptions{
		Cols:                uint16(cols),
		Rows:                uint16(rows),
		ResizeNotifications: true,
	})
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func (t *Terminals) RunTerminalAttach(id, runID string, cols, rows int) (remote.ShellAttachResult, error) {
	if t.stoppedNow() {
		return remote.ShellAttachResult{}, remote.ErrNotReady
	}
	address, err := t.runAddressForAttach(runID)
	if err != nil {
		return remote.ShellAttachResult{}, err
	}
	if t.attach == nil {
		return remote.ShellAttachResult{}, remote.ErrNotReady
	}
	cols, rows = clampSize(cols, rows)
	ctx, cancel := context.WithCancel(t.ctx)
	type attached struct {
		conn core.TerminalConn
		err  error
	}
	done := make(chan attached, 1)
	go func() {
		conn, err := t.attach(ctx, address, model.AttachOptions{
			Cols:                uint16(cols),
			Rows:                uint16(rows),
			ResizeNotifications: true,
		})
		done <- attached{conn: conn, err: err}
	}()
	var got attached
	select {
	case got = <-done:
	case <-time.After(terminalAttachTimeout):
		cancel()
		go func() {
			if late := <-done; late.conn != nil {
				_ = late.conn.Close()
			}
		}()
		return remote.ShellAttachResult{}, remote.ErrNotReady
	}
	if got.err != nil || got.conn == nil {
		cancel()
		return remote.ShellAttachResult{}, remote.ErrNotReady
	}
	stream := t.newFrameStream(got.conn, cols, rows)
	session := &runSession{cancel: cancel, stream: stream}
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		cancel()
		_ = stream.Close()
		return remote.ShellAttachResult{}, remote.ErrNotReady
	}
	byRun := t.runs[id]
	if byRun == nil {
		byRun = make(map[string]*runSession)
		t.runs[id] = byRun
	}
	old := byRun[runID]
	byRun[runID] = session
	t.mu.Unlock()
	if old != nil {
		old.cancel()
		if old.stream != nil {
			_ = old.stream.Close()
		}
	}
	stream.SetWakeHook(t.wakePublish)
	return remote.ShellAttachResult{Cols: cols, Rows: rows}, nil
}

func (t *Terminals) RunTerminalFrame(id, runID string) (remote.ShellFrame, bool) {
	t.mu.Lock()
	byRun := t.runs[id]
	var session *runSession
	if byRun != nil {
		session = byRun[runID]
	}
	t.mu.Unlock()
	if session == nil || session.stream == nil {
		return remote.ShellFrame{}, false
	}
	frame, ok := session.stream.Frame()
	if !ok {
		return remote.ShellFrame{}, false
	}
	return terminalFrame(runID, frame), true
}

func (t *Terminals) RunTerminalRaw(id, runID string, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	t.mu.Lock()
	byRun := t.runs[id]
	var session *runSession
	if byRun != nil {
		session = byRun[runID]
	}
	t.mu.Unlock()
	if session == nil || session.stream == nil {
		return remote.ErrNotReady
	}
	if _, err := session.stream.Write(data); err != nil {
		return remote.ErrNotReady
	}
	return nil
}

func (t *Terminals) RunTerminalResize(id, runID string, cols, rows int) error {
	t.mu.Lock()
	byRun := t.runs[id]
	var session *runSession
	if byRun != nil {
		session = byRun[runID]
	}
	t.mu.Unlock()
	if session == nil || session.stream == nil {
		return remote.ErrNotReady
	}
	if !validSize(cols, rows) {
		return remote.ErrUnsupported
	}
	if err := session.stream.Resize(cols, rows); err != nil {
		return remote.ErrNotReady
	}
	return nil
}

func (t *Terminals) RunTerminalDetach(id, runID string) {
	t.mu.Lock()
	byRun := t.runs[id]
	if byRun == nil {
		t.mu.Unlock()
		return
	}
	session := byRun[runID]
	delete(byRun, runID)
	if len(byRun) == 0 {
		delete(t.runs, id)
	}
	t.mu.Unlock()
	if session != nil {
		session.cancel()
		if session.stream != nil {
			_ = session.stream.Close()
		}
	}
}

func (t *Terminals) ShellAttach(id string, cols, rows int) (remote.ShellAttachResult, error) {
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return remote.ShellAttachResult{}, remote.ErrNotReady
	}
	if t.shell.address == "" {
		t.adoptShellLocked()
	}
	if t.shell.address == "" || t.shell.state != "connected" || t.attach == nil {
		t.mu.Unlock()
		return remote.ShellAttachResult{}, remote.ErrNotReady
	}
	address := t.shell.address
	if cols <= 0 || rows <= 0 {
		cols, rows = t.shellCols, t.shellRows
	}
	cols, rows = clampSize(cols, rows)
	t.shellCols, t.shellRows = cols, rows
	ctx, cancel := context.WithCancel(t.ctx)
	session := &shellSession{
		ctx:      ctx,
		cancel:   cancel,
		cols:     cols,
		rows:     rows,
		starting: true,
	}
	old := t.shells[id]
	t.shells[id] = session
	var streams []core.TerminalStream
	for _, other := range t.shells {
		if other != session && other.stream != nil {
			streams = append(streams, other.stream)
		}
	}
	t.mu.Unlock()

	if old != nil {
		old.cancel()
		if old.stream != nil {
			_ = old.stream.Close()
		}
	}
	for _, stream := range streams {
		_ = stream.Resize(cols, rows)
	}
	go t.beginShellAttach(id, session, address)
	return remote.ShellAttachResult{Cols: cols, Rows: rows}, nil
}

func (t *Terminals) ShellFrame(id string) (remote.ShellFrame, bool) {
	t.mu.Lock()
	session := t.shells[id]
	if session == nil {
		t.mu.Unlock()
		return remote.ShellFrame{}, false
	}
	stream := session.stream
	startErr := session.startErr
	endSent := session.endSent
	if startErr != nil && !endSent {
		session.endSent = true
	}
	t.mu.Unlock()
	if stream != nil {
		if frame, ok := stream.Frame(); ok {
			return terminalFrame("", frame), true
		}
		return remote.ShellFrame{}, false
	}
	if startErr != nil && !endSent {
		return remote.ShellFrame{
			AtMS:   time.Now().UnixMilli(),
			Closed: true,
			Error:  startErr.Error(),
		}, true
	}
	return remote.ShellFrame{}, false
}

func (t *Terminals) ShellRaw(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	stream := t.anyShellStream()
	if stream == nil {
		return remote.ErrNotReady
	}
	if _, err := stream.Write(data); err != nil {
		return remote.ErrNotReady
	}
	return nil
}

func (t *Terminals) ShellResize(cols, rows int) error {
	t.mu.Lock()
	if t.stopped || t.shell.address == "" || t.shell.state != "connected" {
		t.mu.Unlock()
		return remote.ErrNotReady
	}
	if !validSize(cols, rows) {
		t.mu.Unlock()
		return remote.ErrUnsupported
	}
	t.shellCols, t.shellRows = cols, rows
	streams := make([]core.TerminalStream, 0, len(t.shells))
	for _, session := range t.shells {
		if session.stream != nil {
			streams = append(streams, session.stream)
		}
	}
	t.mu.Unlock()
	for _, stream := range streams {
		if err := stream.Resize(cols, rows); err != nil {
			return remote.ErrNotReady
		}
	}
	return nil
}

func (t *Terminals) ShellDetach(id string) {
	t.mu.Lock()
	session := t.shells[id]
	delete(t.shells, id)
	t.mu.Unlock()
	if session != nil {
		session.cancel()
		if session.stream != nil {
			_ = session.stream.Close()
		}
	}
}

func (t *Terminals) beginShellAttach(id string, session *shellSession, address string) {
	type attached struct {
		conn core.TerminalConn
		err  error
	}
	done := make(chan attached, 1)
	go func() {
		conn, err := t.attach(session.ctx, address, model.AttachOptions{
			Cols:                uint16(session.cols),
			Rows:                uint16(session.rows),
			ResizeNotifications: true,
		})
		done <- attached{conn: conn, err: err}
	}()
	var got attached
	select {
	case got = <-done:
	case <-time.After(terminalAttachTimeout):
		session.cancel()
		go func() {
			if late := <-done; late.conn != nil {
				_ = late.conn.Close()
			}
		}()
		t.failShellSession(id, session, errors.New("连接终端超时"))
		return
	}
	if got.err != nil || got.conn == nil {
		if got.err == nil {
			got.err = errors.New("终端没有返回连接")
		}
		t.failShellSession(id, session, got.err)
		return
	}
	stream := t.newFrameStream(got.conn, session.cols, session.rows)
	t.mu.Lock()
	if t.stopped || t.shells[id] != session {
		t.mu.Unlock()
		session.cancel()
		_ = stream.Close()
		return
	}
	session.stream = stream
	session.starting = false
	cols, rows := t.shellCols, t.shellRows
	t.mu.Unlock()
	if cols != session.cols || rows != session.rows {
		_ = stream.Resize(cols, rows)
	}
	stream.SetWakeHook(t.wakePublish)
	t.changed()
}

func (t *Terminals) failShellSession(id string, session *shellSession, err error) {
	t.mu.Lock()
	if t.stopped || t.shells[id] != session {
		t.mu.Unlock()
		return
	}
	session.starting = false
	session.startErr = err
	t.mu.Unlock()
	t.changed()
}

func (t *Terminals) runAddressForAttach(runID string) (string, error) {
	runID = strings.TrimSpace(runID)
	if strings.HasPrefix(runID, model.ChatTerminalAddressPrefix) {
		address := strings.TrimSpace(strings.TrimPrefix(runID, model.ChatTerminalAddressPrefix))
		if address == "" {
			return "", remote.ErrUnknownRun
		}
		t.mu.Lock()
		_, ok := t.state.Terminals[address]
		t.mu.Unlock()
		if !ok && t.cfg.HasTerminal != nil {
			ok = t.cfg.HasTerminal(address)
		}
		if !ok {
			return "", remote.ErrUnknownRun
		}
		return address, nil
	}
	r, ok := t.run(runID)
	if !ok || r.Terminal == "" {
		return "", remote.ErrUnknownRun
	}
	return r.Terminal, nil
}

func (t *Terminals) anyShellStream() core.TerminalStream {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, session := range t.shells {
		if session.stream != nil {
			return session.stream
		}
	}
	return nil
}

func (t *Terminals) stoppedNow() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopped
}

func terminalFrame(runID string, frame model.TerminalFrame) remote.ShellFrame {
	return remote.ShellFrame{
		Cols:     frame.Cols,
		Rows:     frame.Rows,
		Data:     frame.Data,
		AtMS:     time.Now().UnixMilli(),
		RunID:    runID,
		Closed:   frame.Closed,
		ExitCode: frame.ExitCode,
		Error:    frame.Error,
	}
}

func clampSize(cols, rows int) (int, int) {
	if cols <= 0 || rows <= 0 {
		return model.DefaultTerminalCols, model.DefaultTerminalRows
	}
	return min(cols, model.MaxTerminalCols), min(rows, model.MaxTerminalRows)
}

func validSize(cols, rows int) bool {
	return cols > 0 && rows > 0 && cols <= model.MaxTerminalCols && rows <= model.MaxTerminalRows
}
