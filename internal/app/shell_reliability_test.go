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
	a := h.app
	a.openShellPanel()
	h.waitFor("live", func() bool { return a.shell.phase == shellLive })
	address := a.shell.address
	for attempt := 0; attempt < 3; attempt++ {
		conn := h.connFor(address)
		conn.end(io.EOF)
		h.waitFor("reconnected or failed", func() bool {
			return a.shell.phase == shellFailed || (a.shell.phase == shellLive && a.shell.conn != conn)
		})
	}
	if a.shell.phase != shellFailed || len(h.attachCalls()) != 3 {
		t.Fatalf("immediate EOFs reset the budget: phase=%d attaches=%d", a.shell.phase, len(h.attachCalls()))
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
			a.openShellPanel()
			h.waitFor("started", func() bool { return a.shell.phase == shellLive || a.shell.phase == shellFailed })
			if !firstAttach {
				h.runner.mu.Lock()
				h.runner.getErr = errors.New("workspace: needs_login")
				h.runner.mu.Unlock()
				h.connFor(a.shell.address).end(io.EOF)
				h.waitFor("failed", func() bool { return a.shell.phase == shellFailed })
				h.runner.mu.Lock()
				h.runner.getErr = nil
				h.runner.mu.Unlock()
			}
			address := a.shell.address
			if address == "" {
				t.Fatal("attach failure discarded the created shell address")
			}
			h.mu.Lock()
			h.attachErr = nil
			h.mu.Unlock()
			// Still the same project scope: the project target keeps the
			// shell on /srv/project even though the local cwd moved. Retry
			// must reattach the created terminal, not start another Run.
			a.cwd = "/local/other"
			tt := ui.NewTester(a.View, 1000, 700)
			if err := tt.Click("retry shell"); err != nil {
				t.Fatal(err)
			}
			h.waitFor("retry live", func() bool { return a.shell.phase == shellLive })
			_, kills, rms, specs := h.runner.snapshot()
			if a.shell.address != address || a.shell.on != "workspace" || a.shell.cwd != "/srv/project" ||
				len(kills) != 0 || len(rms) != 0 || len(specs) != 1 {
				t.Fatalf("retry replaced session: %s %s %s kills=%v rms=%v runs=%d",
					a.shell.address, a.shell.on, a.shell.cwd, kills, rms, len(specs))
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
	a.openShellPanel()
	h.waitFor("live", func() bool { return a.shell.phase == shellLive })
	tt := ui.NewTester(a.View, 1100, 760)
	address := a.shell.address
	old := a.shell.screen.(termScreen)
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
	if !tt.HasText("shell 连接已断开，重连中") || !tt.HasText("local") {
		t.Fatalf("missing reconnect state: %v", tt.Texts())
	}
	if err := tt.Click("close shell"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("draft during reconnect")
	release()
	h.waitFor("reconnected while hidden", func() bool { return a.shell.phase == shellLive })
	fresh := h.connFor(address)
	fresh.feed("Welcome to fish, the friendly interactive shell\r\n" +
		"Type help for instructions on how to use fish\r\n" +
		"\x1b[32m➜\x1b[0m  jijm \x1b[36mgit:(master)\x1b[0m pwd\r\n" + a.cwd + "\r\n" +
		"\x1b[32m➜\x1b[0m  jijm \x1b[36mgit:(master)\x1b[0m ")
	waitShellText(t, a, "pwd")
	tt.Frame()
	requireFocused(t, tt, "message", "recovery while hidden")
	if err := tt.Click("open shell"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	requireFocused(t, tt, "Terminal", "reopen recovered shell")
	recovered := a.shell.screen.(termScreen)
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
	tt.SetSize(900, 650)
	tt.Frame()
	tt.Frame()
	if a.shell.address != address || fresh.isClosed() || !tt.HasText("shell 已连接") {
		t.Fatal("resize or reopening dropped the recovered session")
	}
	_, kills, rms, specs := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 || len(specs) != 1 {
		t.Fatalf("recovery restarted program: kills=%v rms=%v runs=%d", kills, rms, len(specs))
	}
}

// TestShellParkedExitIsFoundOnResume: a parked scope has no stream, so a
// shell that ends while inactive is discovered by the Get that precedes
// reattaching. The finished record brings its exit code into the drawer.
func TestShellParkedExitIsFoundOnResume(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.git.open = false
	a.projects = []Project{
		{ID: "pa", Name: "A", Machine: "boxa", Path: "/proj/a"},
		{ID: "pb", Name: "B", Machine: "boxb", Path: "/proj/b"},
	}
	a.selectProject("pa")
	a.openShellPanel()
	h.waitFor("A live", func() bool { return a.shell.phase == shellLive })
	addrA := a.shell.address

	a.selectProject("pb")
	h.waitFor("B live", func() bool { return a.shell.phase == shellLive && a.shell.cwd == "/proj/b" })

	// A exits in hc while B is active. The parked state cannot see it.
	code := int32(9)
	h.runner.mu.Lock()
	h.runner.getState = "finished"
	h.runner.getExit = &code
	h.runner.mu.Unlock()

	a.selectProject("pa")
	h.waitFor("A resumes as exited", func() bool {
		return a.shell.phase == shellExited && a.shell.address == addrA
	})
	text, ok := shellExitSummary(a.shell.exitErr)
	if text != "退出码 9" || ok {
		t.Fatalf("summary %q ok=%v, want the parked exit code", text, ok)
	}
	if n := len(h.attachCalls()); n != 2 {
		t.Fatalf("attach calls %d, want only the two first attaches", n)
	}
	_, kills, rms, specs := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 || len(specs) != 2 {
		t.Fatalf("resume touched terminals: kills %v rms %v runs %d", kills, rms, len(specs))
	}
	tt := ui.NewTester(a.View, 1200, 800)
	if !tt.HasText("退出码 9") || !tt.HasText("/proj/a") {
		t.Fatalf("A's exit state missing: %v", tt.Texts())
	}
}

func TestShellUnavailableIsNotAProgramExit(t *testing.T) {
	for _, state := range []string{"lost", "removed", "unknown"} {
		t.Run(state, func(t *testing.T) {
			h := newShellHarness(t)
			a := h.app
			h.runner.getState = state
			a.openShellPanel()
			h.waitFor("live", func() bool { return a.shell.phase == shellLive })
			h.connFor(a.shell.address).end(&hc.AttachCloseError{Reason: "disconnected"})
			h.waitFor("liveness resolved", func() bool { return a.shell.phase == shellExited || a.shell.phase == shellFailed })
			if a.shell.phase != shellFailed || a.shell.exitErr != nil {
				t.Fatalf("%s was presented as program exit: phase=%d err=%v", state, a.shell.phase, a.shell.exitErr)
			}
		})
	}
}
