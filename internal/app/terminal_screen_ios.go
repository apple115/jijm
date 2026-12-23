//go:build ios

package app

import (
	"io"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/iosnative/iosterm"

	jui "jijm/internal/ui"
)

type terminalScreen interface {
	Resize(cols, rows int)
	Size() (cols, rows int)
	Text() string
	Done() <-chan struct{}
	Close() error
	View() ui.Element
}

type iosTermScreen struct {
	view      iosterm.TermView
	conn      io.ReadWriteCloser
	observe   bool
	done      chan struct{}
	closeOnce sync.Once
	subs      []io.Closer

	mu       sync.Mutex
	cols     int
	rows     int
	fontSize float64
	dark     bool
}

func newIOSTermScreen(conn io.ReadWriteCloser, observe bool) (terminalScreen, error) {
	v, err := iosterm.NewTermView()
	if err != nil {
		return newFallbackTermScreen(conn, observe), nil
	}
	ts := &iosTermScreen{
		view:     v,
		conn:     conn,
		observe:  observe,
		done:     make(chan struct{}),
		cols:     80,
		rows:     24,
		fontSize: 12,
	}
	if !observe {
		ts.subs = append(ts.subs, v.OnInput(func(data []byte) {
			writeIOSTermInput(ts.conn, data)
		}))
	}
	ts.subs = append(ts.subs, v.OnResize(func(cols, rows int) {
		ts.mu.Lock()
		ts.cols, ts.rows = cols, rows
		ts.mu.Unlock()
	}))
	startIOSTermPump(conn, v, func() { _ = ts.Close() })
	return ts, nil
}

func (ts *iosTermScreen) Resize(cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	ts.mu.Lock()
	ts.cols, ts.rows = cols, rows
	ts.mu.Unlock()
}

func (ts *iosTermScreen) Size() (int, int) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.cols, ts.rows
}

func (ts *iosTermScreen) Text() string { return ts.view.PlainText() }

func (ts *iosTermScreen) Done() <-chan struct{} { return ts.done }

func (ts *iosTermScreen) Close() error {
	var err error
	ts.closeOnce.Do(func() {
		for _, sub := range ts.subs {
			if sub != nil {
				_ = sub.Close()
			}
		}
		ts.subs = nil
		if ts.conn != nil {
			err = ts.conn.Close()
		}
		mygo.RunOnMain(func() { _ = ts.view.Close() })
		close(ts.done)
	})
	return err
}

func (ts *iosTermScreen) View() ui.Element {
	dark := ui.Current().Theme().Dark
	ts.mu.Lock()
	changed := ts.dark != dark
	ts.dark = dark
	fontSize := ts.fontSize
	ts.mu.Unlock()
	if changed {
		ts.view.SetAppearance(dark, fontSize)
	}
	return ui.NativeView(ts.view).Style(s.Width(s.Fill), s.Height(s.Fill))
}

type fallbackTermScreen struct {
	conn      io.ReadWriteCloser
	done      chan struct{}
	closeOnce sync.Once
	mu        sync.Mutex
	buf       strings.Builder
	cols      int
	rows      int
	rev       *ui.Signal[int]
}

func newFallbackTermScreen(conn io.ReadWriteCloser, _ bool) terminalScreen {
	fs := &fallbackTermScreen{
		conn: conn,
		done: make(chan struct{}),
		cols: 80,
		rows: 24,
		rev:  ui.NewSignal(0),
	}
	startFallbackTermPump(conn, &fs.mu, &fs.buf, func() {
		fs.rev.Set(fs.rev.Peek() + 1)
	}, func() {
		_ = fs.Close()
	})
	return fs
}

func (fs *fallbackTermScreen) Resize(cols, rows int) {
	fs.mu.Lock()
	fs.cols, fs.rows = cols, rows
	fs.mu.Unlock()
}

func (fs *fallbackTermScreen) Size() (int, int) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.cols, fs.rows
}

func (fs *fallbackTermScreen) Text() string {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.buf.String()
}

func (fs *fallbackTermScreen) Done() <-chan struct{} { return fs.done }

func (fs *fallbackTermScreen) Close() error {
	var err error
	fs.closeOnce.Do(func() {
		if fs.conn != nil {
			err = fs.conn.Close()
		}
		close(fs.done)
	})
	return err
}

func (fs *fallbackTermScreen) View() ui.Element {
	return ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(jui.Space8)).Children(func() {
		ui.Dynamic(func() {
			fs.rev.Get()
			ui.Text(fs.Text()).Style(s.Font("monospace"), s.FontSize(11.5), s.TextColor(s.Palette.Text))
		})
	})
}

func appTerminalScreen(conn io.ReadWriteCloser, observe bool) (terminalScreen, error) {
	return newIOSTermScreen(conn, observe)
}

func newRunTerminalEmulator(conn io.ReadWriteCloser) (terminalScreen, error) {
	return newIOSTermScreen(conn, false)
}

func newRemoteTerminalEmulator(conn io.ReadWriteCloser) (terminalScreen, error) {
	return newIOSTermScreen(conn, true)
}
