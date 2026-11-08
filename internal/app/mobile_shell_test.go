package app

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"jijm/internal/remote"
)

func mobileShellHarness(t *testing.T) *shellHarness {
	t.Helper()
	h := newShellHarness(t)
	h.app.cwd = "/w"
	return h
}

func TestMobileShellStateBeforeStart(t *testing.T) {
	a := mobileShellHarness(t).app

	status := a.ShellState()
	if status.State != "none" || status.Status != "未连接" || status.Running {
		t.Fatalf("idle status = %+v", status)
	}
	if status.Host != "local" || status.Cwd != "/w" {
		t.Fatalf("idle target = %q:%q, want local:/w", status.Host, status.Cwd)
	}
	text := a.ShellText()
	if text.Text != "" || text.AtMS == 0 || text.State != "none" {
		t.Fatalf("idle text = %+v", text)
	}
}

func TestMobileShellProjectsLiveScreen(t *testing.T) {
	h := mobileShellHarness(t)
	a := h.app
	a.openShellPanel()
	h.waitFor("shell live", func() bool { return a.shell.phase == shellLive })

	status := a.ShellState()
	if status.State != "connected" || status.Status != "已连接" || !status.Running {
		t.Fatalf("live status = %+v", status)
	}
	if status.Host != "local" || status.Cwd != "/w" {
		t.Fatalf("live target = %q:%q, want local:/w", status.Host, status.Cwd)
	}

	conn := h.connFor("t41")
	screen := h.screenFor(conn)
	if screen == nil {
		t.Fatal("no screen was built")
	}
	screen.setText("$ ls\nREADME.md\n$ ")
	text := a.ShellText()
	if text.Text != "$ ls\nREADME.md\n$ " || text.AtMS == 0 {
		t.Fatalf("live text = %+v", text)
	}
}

func TestMobileShellTextKeepsTailUnderCap(t *testing.T) {
	h := mobileShellHarness(t)
	a := h.app
	a.openShellPanel()
	h.waitFor("shell live", func() bool { return a.shell.phase == shellLive })
	screen := h.screenFor(h.connFor("t41"))

	screen.setText("HEAD" + strings.Repeat("字", remote.MaxShellTextBytes) + "TAIL")
	text := a.ShellText()
	if len(text.Text) > remote.MaxShellTextBytes {
		t.Fatalf("text is %d bytes, cap %d", len(text.Text), remote.MaxShellTextBytes)
	}
	if !strings.HasSuffix(text.Text, "TAIL") {
		t.Fatalf("text does not keep the tail: %q", tail(text.Text, 16))
	}
	if strings.HasPrefix(text.Text, "HEAD") {
		t.Fatal("text kept the head instead of the tail")
	}
	if !utf8.ValidString(text.Text) {
		t.Fatal("text cut through a rune")
	}
}

// tail returns the last n bytes, for failure messages.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func TestMobileShellInputAndKeysWriteToStream(t *testing.T) {
	h := mobileShellHarness(t)
	a := h.app
	a.openShellPanel()
	h.waitFor("shell live", func() bool { return a.shell.phase == shellLive })
	conn := h.connFor("t41")

	if err := a.ShellInput("ls -la", true); err != nil {
		t.Fatalf("ShellInput: %v", err)
	}
	if got := string(conn.written); got != "ls -la\r" {
		t.Fatalf("written = %q, want %q", got, "ls -la\r")
	}

	mark := len(conn.written)
	if err := a.ShellInput("", false); err != nil {
		t.Fatalf("empty ShellInput: %v", err)
	}
	if got := string(conn.written[mark:]); got != "" {
		t.Fatalf("empty input wrote %q", got)
	}

	mark = len(conn.written)
	if err := a.ShellKeys([]string{"ctrl+c", "up", "enter"}); err != nil {
		t.Fatalf("ShellKeys: %v", err)
	}
	if got, want := string(conn.written[mark:]), "\x03\x1b[A\r"; got != want {
		t.Fatalf("keys wrote %q, want %q", got, want)
	}

	if err := a.ShellKeys([]string{"rm -rf /"}); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("unknown key error = %v, want unsupported", err)
	}
	if err := a.ShellKeys(nil); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("empty keys error = %v, want unsupported", err)
	}
}

func TestMobileShellInputKeysRequireLiveShell(t *testing.T) {
	h := mobileShellHarness(t)
	a := h.app

	if err := a.ShellInput("ls", true); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("idle ShellInput = %v, want not_ready", err)
	}
	if err := a.ShellKeys([]string{"enter"}); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("idle ShellKeys = %v, want not_ready", err)
	}

	a.openShellPanel()
	h.waitFor("shell live", func() bool { return a.shell.phase == shellLive })
	// A reconnect keeps the last screen but no stream, so input must not look
	// as if it reached the program.
	a.clearShell()
	a.shell.phase = shellReconnecting
	if err := a.ShellInput("ls", true); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("reconnecting ShellInput = %v, want not_ready", err)
	}
	if err := a.ShellKeys([]string{"enter"}); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("reconnecting ShellKeys = %v, want not_ready", err)
	}
}

func TestMobileShellStartIsIdempotentAndRestartStartsFresh(t *testing.T) {
	h := mobileShellHarness(t)
	a := h.app

	if err := a.ShellStart(); err != nil {
		t.Fatalf("ShellStart: %v", err)
	}
	h.waitFor("shell live", func() bool { return a.shell.phase == shellLive })
	if _, _, _, specs := h.runner.snapshot(); len(specs) != 1 {
		t.Fatalf("run specs = %d, want 1", len(specs))
	}

	if err := a.ShellStart(); err != nil {
		t.Fatalf("second ShellStart: %v", err)
	}
	if _, _, _, specs := h.runner.snapshot(); len(specs) != 1 {
		t.Fatalf("a live shell was started again: %d run specs", len(specs))
	}

	if err := a.ShellRestart(); err != nil {
		t.Fatalf("ShellRestart: %v", err)
	}
	h.waitFor("restarted shell live", func() bool {
		_, _, _, specs := h.runner.snapshot()
		return a.shell.phase == shellLive && len(specs) == 2
	})
	_, kills, _, specs := h.runner.snapshot()
	if len(kills) == 0 || kills[0] != "t41" {
		t.Fatalf("kills = %v, want the old t41", kills)
	}
	if specs[1].Cwd != "/w" || specs[1].On != "" {
		t.Fatalf("restarted spec = %+v", specs[1])
	}
}

func TestMobileShellStartRequiresHC(t *testing.T) {
	a := New("")
	a.cwd = "/w"
	if err := a.ShellStart(); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("ShellStart = %v, want not_ready", err)
	}
	if err := a.ShellRestart(); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("ShellRestart = %v, want not_ready", err)
	}
}
