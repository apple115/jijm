package app

import (
	"io"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func TestShellDrawerTargetSurvivesProjectAndChatSwitch(t *testing.T) {
	for _, machine := range []string{"", "workspace"} {
		t.Run("from-"+machine, func(t *testing.T) {
			h := newShellFocusHarness(t)
			a := h.app
			a.git.open = false
			other := "workspace"
			if machine != "" {
				other = ""
			}
			a.projects = []Project{
				{ID: "first", Machine: machine, Path: "/first"},
				{ID: "second", Machine: other, Path: "/second"},
			}
			a.selectProject("first")
			host := machine
			if host == "" {
				host = "local"
			}
			tt := ui.NewTester(a.View, 1000, 700)
			if !tt.HasText(host) || !tt.HasText("shell 未连接") {
				t.Fatalf("idle target missing: %v", tt.Texts())
			}
			release := h.blockRuns()
			if err := tt.Click("open shell"); err != nil {
				t.Fatal(err)
			}
			h.waitRunEntered()
			a.selectProject("second")
			tt.Frame()
			if got, cwd := a.shellDisplayTarget(); got != host || cwd != "/first" || !tt.HasText("shell 连接中") {
				t.Fatalf("pending connection relabelled: %s %s, %v", got, cwd, tt.Texts())
			}
			if err := tt.Click("message"); err != nil {
				t.Fatal(err)
			}
			tt.Type("draft while connecting")
			release()
			h.waitFor("live", func() bool { return a.shell.phase == shellLive })
			tt.Frame()
			requireFocused(t, tt, "message", "connection must not steal composer focus")
			address, screen, conn := a.shell.address, a.shell.screen, a.shell.conn
			if !tt.HasText("shell 已连接") || !tt.HasText(host) {
				t.Fatalf("live target missing: %v", tt.Texts())
			}
			if err := tt.Click("open shell"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			second := newChatState("other project", "second")
			a.chats = append(a.chats, second)
			a.selectChat(second.meta.ID)
			tt.Frame()
			if err := tt.Click("open shell"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if got, cwd := a.shellDisplayTarget(); got != host || cwd != "/first" || !tt.HasText(host) ||
				a.shell.address != address || a.shell.screen != screen || a.shell.conn != conn {
				t.Fatalf("chat switch replaced/relabelled session: %s %s %s", got, cwd, a.shell.address)
			}
			requireFocused(t, tt, "Shell terminal", "after changing chat and reopening")
			_, kills, rms, specs := h.runner.snapshot()
			if len(specs) != 1 || len(kills) != 0 || len(rms) != 0 || specs[0].On != machine {
				t.Fatalf("switch touched shell: specs=%v kills=%v rms=%v", specs, kills, rms)
			}
			// Restart is the explicit action that moves to the new project.
			if err := tt.Click("restart shell"); err != nil {
				t.Fatal(err)
			}
			h.waitFor("restarted", func() bool { return a.shell.phase == shellLive && a.shell.address != address })
			_, _, _, specs = h.runner.snapshot()
			if len(specs) != 2 || specs[1].On != other || specs[1].Cwd != "/second" {
				t.Fatalf("explicit restart target: %v", specs)
			}
		})
	}
}

func TestShellDrawerHidesWhileStartingAndReconnecting(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	a.git.open = false
	a.projects = []Project{{ID: "remote", Machine: "workspace", Path: "/srv/project"}}
	a.selectProject("remote")
	release := h.blockRuns()
	tt := ui.NewTester(a.View, 1000, 700)
	if err := tt.Click("open shell"); err != nil {
		t.Fatal(err)
	}
	h.waitRunEntered()
	if err := tt.Click("open shell"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	requireFocused(t, tt, "message", "hiding a starting shell")
	release()
	h.waitFor("live while hidden", func() bool { return a.shell.phase == shellLive })
	tt.Frame()
	requireFocused(t, tt, "message", "start completes while hidden")
	address, screen := a.shell.address, a.shell.screen
	if a.shell.open {
		t.Fatal("start reopened the drawer")
	}
	if err := tt.Click("open shell"); err != nil {
		t.Fatal(err)
	}
	releaseAttach := h.blockAttach()
	h.connFor(address).end(io.EOF)
	h.waitAttachEntered()
	tt.Frame()
	if !tt.HasText("shell 连接已断开，重连中") || !tt.HasText("workspace") {
		t.Fatalf("reconnect target/state missing: %v", tt.Texts())
	}
	if err := tt.Click("close shell"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.shell.phase != shellReconnecting || a.shell.screen != screen || a.shell.address != address {
		t.Fatal("hiding interrupted reconnect or discarded output")
	}
	releaseAttach()
	h.waitFor("reconnected while hidden", func() bool { return a.shell.phase == shellLive })
	tt.Frame()
	requireFocused(t, tt, "message", "reconnect completes while hidden")
	if a.shell.open || a.shell.address != address || a.shell.on != "workspace" {
		t.Fatal("reconnect changed visibility or target")
	}
	_, kills, rms, specs := h.runner.snapshot()
	if len(specs) != 1 || len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("hiding restarted/killed shell: specs=%v kills=%v rms=%v", specs, kills, rms)
	}
	if err := tt.Click("open shell"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	requireFocused(t, tt, "Shell terminal", "reopening reconnected shell")
}

// Use the real native terminal over a fake stream to verify resize propagation,
// terminal keyboard input and preserved scrollback, and optionally render it.
func TestShellDrawerNativeTerminal(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.git.open = false
	a.cfg.Theme = "light"
	a.projects = []Project{{ID: "remote", Name: "jijm", Machine: "workspace", Path: "/srv/jijm"}}
	a.selectProject("remote")
	a.active().meta.Title = "jijm"
	a.shell.newTerm = func(conn io.ReadWriteCloser, _ bool) (terminalScreen, error) {
		term, err := terminal.New(terminal.Options{Conn: conn})
		if err != nil {
			return nil, err
		}
		return termScreen{term}, nil
	}
	tt := ui.NewTester(a.View, 1200, 800)
	entry, ok := tt.Find("open shell")
	composer, _ := tt.Find("composer")
	if !ok || entry.Y < composer.Y+composer.H || entry.X < composer.X {
		t.Fatalf("entry not below composer: entry=%+v composer=%+v", entry, composer)
	}
	if err := tt.Click("open shell"); err != nil {
		t.Fatal(err)
	}
	h.waitFor("live", func() bool { return a.shell.phase == shellLive })
	conn := h.connFor(a.shell.address)
	conn.feed("\x1b[32mdev@workspace\x1b[0m \x1b[36m/srv/jijm\x1b[0m $ pwd\r\n/srv/jijm\r\n\r\n" +
		"\x1b[32mdev@workspace\x1b[0m \x1b[36m/srv/jijm\x1b[0m $ ")
	waitShellText(t, a, "pwd")
	tt.Frame()
	tt.Frame()
	requireFocused(t, tt, "Terminal", "native shell opens")
	tt.Type("echo hello")
	tt.Key(0, ui.KeyEnter)
	// Native terminal writes drain asynchronously from its input queue.
	deadline := time.Now().Add(time.Second)
	var written string
	for {
		conn.mu.Lock()
		written = string(conn.written)
		conn.mu.Unlock()
		if written == "echo hello\r" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("native terminal input %q", written)
		}
		time.Sleep(time.Millisecond)
	}
	wideCols, _ := a.shell.screen.Size()
	drawer, _ := tt.Find("personal shell drawer")
	handle, _ := tt.Find("resize shell drawer")
	tt.Press(handle.X+handle.W/2, handle.Y+2)
	tt.Move(handle.X+handle.W/2, handle.Y-78)
	tt.Release(handle.X+handle.W/2, handle.Y-78)
	tt.Frame()
	grown, _ := tt.Find("personal shell drawer")
	if grown.H < drawer.H+79 {
		t.Fatalf("drag did not grow drawer: before=%+v after=%+v", drawer, grown)
	}
	a.appendUser("检查当前项目目录")
	a.appendAssistant("shell-preview", "可以继续在上方输入消息。")
	a.draft = "检查测试结果"
	a.git.open = true
	a.inspector.tab = inspectorBrowser
	a.browser.address = "http://localhost:3000"
	tt.Frame()
	inspector, _ := tt.Find("inspector pane")
	drawer, _ = tt.Find("personal shell drawer")
	if drawer.X+drawer.W > inspector.X || inspector.H < 700 {
		t.Fatalf("drawer changed inspector layout: drawer=%+v inspector=%+v", drawer, inspector)
	}
	a.git.open = false
	for _, size := range [][2]int{{620, 480}, {390, 420}, {390, 320}} {
		tt.SetSize(size[0], size[1])
		tt.Frame()
		tt.Frame()
		drawer, ok := tt.Find("personal shell drawer")
		closeButton, _ := tt.Find("close shell")
		composer, _ := tt.Find("composer")
		entry, _ := tt.Find("open shell")
		message, _ := tt.Find("message")
		if !ok || drawer.X < 0 || drawer.Y < entry.Y+entry.H || drawer.X+drawer.W > float32(size[0]) ||
			drawer.Y+drawer.H > float32(size[1])+1 || closeButton.X+closeButton.W > drawer.X+drawer.W ||
			composer.Y < 0 || composer.Y+composer.H > entry.Y || message.H < 36 {
			t.Fatalf("drawer unusable at %v: drawer=%+v composer=%+v entry=%+v close=%+v", size, drawer, composer, entry, closeButton)
		}
		cols, rows := a.shell.screen.Size()
		if cols >= wideCols || cols < 10 || rows < 1 {
			t.Fatalf("native terminal did not resize: wide=%d narrow=%dx%d", wideCols, cols, rows)
		}
		// The native terminal reports its size from a goroutine; wait for the
		// latest request instead of reading the stream synchronously.
		resizeDeadline := time.Now().Add(time.Second)
		for {
			conn.mu.Lock()
			lastSize := conn.resizes[len(conn.resizes)-1]
			conn.mu.Unlock()
			if lastSize == [2]int{cols, rows} {
				break
			}
			if time.Now().After(resizeDeadline) {
				t.Fatalf("stream resize %v, screen %dx%d", lastSize, cols, rows)
			}
			time.Sleep(time.Millisecond)
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	requireFocused(t, tt, "Terminal", "native Escape stays in terminal")
	deadline = time.Now().Add(time.Second)
	for {
		conn.mu.Lock()
		written = string(conn.written)
		conn.mu.Unlock()
		if written == "echo hello\r\x1b" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Escape did not reach shell: %q", written)
		}
		time.Sleep(time.Millisecond)
	}
	if err := tt.Click("open shell"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	requireFocused(t, tt, "message", "entry collapses drawer")
	if err := tt.Click("open shell"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	requireFocused(t, tt, "Terminal", "native shell reopens")
	waitShellText(t, a, "pwd")
}
