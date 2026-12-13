package app

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

func TestShellFlappingStreamsSpendReconnectBudget(t *testing.T) {
	old := shellReconnectDelays
	shellReconnectDelays = []time.Duration{0, 0}
	t.Cleanup(func() { shellReconnectDelays = old })
	h := newShellHarness(t)
	item := openTerminal(t, h)
	address := item.address
	for attempt := 0; attempt < 3; attempt++ {
		conn := h.connFor(address)
		conn.end(io.EOF)
		h.waitFor("reconnected or failed", func() bool {
			return item.phase == shellFailed || (item.phase == shellLive && item.conn != conn)
		})
	}
	if item.phase != shellFailed || len(h.attachCalls()) != 3 {
		t.Fatalf("immediate EOFs reset the budget: phase=%d attaches=%d", item.phase, len(h.attachCalls()))
	}
	_, kills, rms, specs := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 || len(specs) != 1 {
		t.Fatalf("reconnect touched program: kills=%v rms=%v runs=%d", kills, rms, len(specs))
	}
}

func TestShellRetryKeepsCreatedSessionAndTarget(t *testing.T) {
	old := shellReconnectDelays
	shellReconnectDelays = []time.Duration{0}
	t.Cleanup(func() { shellReconnectDelays = old })
	for _, firstAttach := range []bool{true, false} {
		name := "dropped stream"
		if firstAttach {
			name = "first attach failed"
		}
		t.Run(name, func(t *testing.T) {
			h := newShellHarness(t)
			a := h.app
			a.git.open = false
			a.projects = []Project{{ID: "remote", Machine: "workspace", Path: "/srv/project"}}
			a.selectProject("remote")
			if firstAttach {
				h.attachErr = errors.New("workspace: needs_login")
			}
			a.newTerminalFromSidebar()
			item := a.terminals.selected
			h.waitFor("started", func() bool { return item.phase == shellLive || item.phase == shellFailed })
			if !firstAttach {
				h.runner.mu.Lock()
				h.runner.getErr = errors.New("workspace: needs_login")
				h.runner.mu.Unlock()
				h.connFor(item.address).end(io.EOF)
				h.waitFor("failed", func() bool { return item.phase == shellFailed })
				h.runner.mu.Lock()
				h.runner.getErr = nil
				h.runner.mu.Unlock()
			}
			address := item.address
			if address == "" {
				t.Fatal("attach failure discarded the created terminal address")
			}
			h.mu.Lock()
			h.attachErr = nil
			h.mu.Unlock()
			// The terminal keeps the target it was created on even though
			// the local cwd moved. Retry must reattach the created terminal,
			// not start another Run.
			a.cwd = "/local/other"
			tt := ui.NewTester(a.View, float32(1000), float32(700))
			if err := tt.Click("retry terminal"); err != nil {
				t.Fatal(err)
			}
			h.waitFor("retry live", func() bool { return item.phase == shellLive })
			_, kills, rms, specs := h.runner.snapshot()
			if item.address != address || item.host != "workspace" || item.cwd != "/srv/project" ||
				len(kills) != 0 || len(rms) != 0 || len(specs) != 1 {
				t.Fatalf("retry replaced the session: %s %s %s kills=%v rms=%v runs=%d",
					item.address, item.host, item.cwd, kills, rms, len(specs))
			}
		})
	}
}

// A real mygo screen must retire its EOF marker with the dead stream. The
// retained address and its replacement screen survive hide/reopen and resize.
func TestShellNativeDisconnectRecovery(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.git.open = false
	a.cfg.Theme = "light"
	a.cwd = "/Users/apple115/Develop/jijm"
	a.shell.newTerm = nil // the production mygo terminal
	item := openTerminal(t, h)
	tt := ui.NewTester(a.View, float32(1100), float32(760))
	address := item.address
	old := item.screen.(termScreen)
	conn := h.connFor(address)
	conn.feed("Welcome to fish, the friendly interactive shell\r\n" +
		"Type help for instructions on how to use fish\r\n" +
		"\x1b[32m➜\x1b[0m  jijm \x1b[36mgit:(master)\x1b[0m ")
	waitShellText(t, a, "git:(master)")
	release := h.blockAttach()
	conn.end(io.EOF)
	h.waitAttachEntered()
	select {
	case <-old.Done():
	case <-time.After(time.Second):
		t.Fatal("native terminal did not process EOF")
	}
	if !strings.Contains(string(old.History()), "[Disconnected]") {
		t.Fatal("native EOF marker was not reproduced")
	}
	tt.Frame()
	if !tt.HasText("重连中") {
		t.Fatalf("missing reconnect state: %v", tt.Texts())
	}
	// Leaving the page cancels the attempt in flight (the program keeps
	// running); selecting the row again reattaches the same address.
	a.leaveTerminalPage()
	tt.Frame()
	tt.Type("draft during reconnect")
	release()
	h.waitFor("the cancelled attempt to close its stream", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		var conns []*fakeTermConn
		for _, c := range h.conns {
			if c.address == address {
				conns = append(conns, c)
			}
		}
		return len(conns) == 2 && conns[0].isClosed() && conns[1].isClosed()
	})
	a.selectTerminal(item)
	h.waitFor("the recovered terminal is reattached", func() bool {
		return item.phase == shellLive && item.conn != nil
	})
	fresh := h.connFor(address)
	if fresh == nil || fresh.isClosed() || terminalConn(fresh) != item.conn {
		t.Fatal("output was fed to a stream the page does not show")
	}
	fresh.feed("Welcome to fish, the friendly interactive shell\r\n" +
		"Type help for instructions on how to use fish\r\n" +
		"\x1b[32m➜\x1b[0m  jijm \x1b[36mgit:(master)\x1b[0m pwd\r\n" + a.cwd + "\r\n" +
		"\x1b[32m➜\x1b[0m  jijm \x1b[36mgit:(master)\x1b[0m ")
	waitShellText(t, a, "pwd")
	tt.Frame()
	requireFocused(t, tt, "Terminal", "reopen the recovered terminal")
	recovered := item.screen.(termScreen)
	if recovered.Terminal == old.Terminal || strings.Contains(string(recovered.History()), "[Disconnected]") || len(old.History()) != 0 {
		t.Fatal("dead native screen survived successful recovery")
	}
	tt.Type("echo connected")
	tt.Key(0, ui.KeyEnter)
	tt.Key(0, ui.KeyEscape)
	h.waitFor("input on recovered stream", func() bool {
		fresh.mu.Lock()
		defer fresh.mu.Unlock()
		return string(fresh.written) == "echo connected\r\x1b"
	})
	tt.Resize(float32(900), float32(650))
	tt.Frame()
	tt.Frame()
	if _, live := tt.Find("terminal dot 运行中"); item.address != address || fresh.isClosed() || !live {
		t.Fatal("resize or reopening dropped the recovered session")
	}
	_, kills, rms, specs := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 || len(specs) != 1 {
		t.Fatalf("recovery restarted program: kills=%v rms=%v runs=%d", kills, rms, len(specs))
	}
}

// TestTerminalExitWhileUnselectedIsFoundOnResume: a terminal without a stream
// cannot see its program end, so selecting it again asks hc and shows the
// finished record with its exit code.
func TestTerminalExitWhileUnselectedIsFoundOnResume(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.git.open = false
	first := openTerminal(t, h)
	firstAddress := first.address
	a.leaveTerminalPage()
	second := openTerminal(t, h)
	if second.address == firstAddress {
		t.Fatal("the second terminal reused the first address")
	}

	// The first terminal exits in hc while the second one is on view.
	code := int32(9)
	h.runner.mu.Lock()
	h.runner.getState = "finished"
	h.runner.getExit = &code
	h.runner.mu.Unlock()

	a.selectTerminal(first)
	h.waitFor("the first terminal resumes as exited", func() bool {
		return first.phase == shellExited && first.address == firstAddress
	})
	text, ok := shellExitSummary(first.exitErr)
	if text != "退出码 9" || ok {
		t.Fatalf("summary %q ok=%v, want the finished exit code", text, ok)
	}
	_, kills, rms, specs := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 || len(specs) != 2 {
		t.Fatalf("resume touched terminals: kills %v rms %v runs %d", kills, rms, len(specs))
	}
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	if !tt.HasText("退出码 9") || !tt.HasText("终端 1") {
		t.Fatalf("the exit state is missing: %v", tt.Texts())
	}
}

func TestShellUnavailableIsNotAProgramExit(t *testing.T) {
	for _, state := range []string{"lost", "removed", "unknown"} {
		t.Run(state, func(t *testing.T) {
			h := newShellHarness(t)
			item := openTerminal(t, h)
			address := item.address
			h.runner.mu.Lock()
			h.runner.getState = state
			h.runner.mu.Unlock()
			h.connFor(address).end(&hc.AttachCloseError{Reason: "disconnected"})
			h.waitFor("liveness resolved", func() bool { return item.phase == shellExited || item.phase == shellFailed })
			if item.phase != shellFailed || item.exitErr != nil {
				t.Fatalf("%s was presented as a program exit: phase=%d err=%v", state, item.phase, item.exitErr)
			}
		})
	}
}
