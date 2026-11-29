package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func TestTerminalWorkspaceNativeFocusResize(t *testing.T) {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorTerminal
	a.inspector.width = inspectorWideWidth
	a.appendAssistant("preview", "两个 worker 可以同时工作。检查器缩窄时保留主终端，另一连接会释放；worker 本身继续运行。")
	a.runs = []Run{{ID: "a", Name: "layout-check", Terminal: "t1", ChatID: a.activeChatID}, {ID: "b", Name: "browser-check", Terminal: "t2", ChatID: a.activeChatID}}
	a.selectedRun = "a"
	a.terminalWorkspace.wide = true
	project, _ := a.chatProject()
	a.terminalWorkspace.scope = a.activeChatID + ":" + project.ID
	a.terminalWorkspace.secondID = "b"
	var conns []*fakeTermConn
	for i, st := range []*terminalPanelState{&a.terminal, &a.terminalWorkspace.second} {
		r := a.runs[i]
		conn := newFakeTermConn(r.Terminal, 100, 30)
		term, err := terminal.New(terminal.Options{Conn: conn, Scrollback: 2 << 20})
		if err != nil {
			t.Fatal(err)
		}
		st.runID, st.address, st.phase, st.conn, st.screen = r.ID, r.Terminal, terminalLive, conn, termScreen{term}
		conns = append(conns, conn)
		conn.feed("\x1b[32m" + r.Title() + "\x1b[0m\r\n$ go test ./internal/app\r\nok   jijm/internal/app\r\n$ ")
	}
	t.Cleanup(a.stopTerminal)
	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	tt.Advance(30 * time.Millisecond)
	primary, _ := tt.Find("primary terminal pane")
	secondary, _ := tt.Find("secondary terminal pane")
	tt.Press(secondary.X+100, secondary.Y+80)
	tt.Release(secondary.X+100, secondary.Y+80)
	tt.Type("secondary")
	tt.Press(primary.X+100, primary.Y+80)
	tt.Release(primary.X+100, primary.Y+80)
	tt.Type("primary")
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		conns[0].mu.Lock()
		p := string(conns[0].written)
		conns[0].mu.Unlock()
		conns[1].mu.Lock()
		s := string(conns[1].written)
		conns[1].mu.Unlock()
		if strings.Contains(p, "primary") && strings.Contains(s, "secondary") {
			break
		}
		time.Sleep(time.Millisecond)
	}
	for i, want := range []string{"primary", "secondary"} {
		conns[i].mu.Lock()
		got := string(conns[i].written)
		conns[i].mu.Unlock()
		if got != want {
			t.Fatalf("pane %d input=%q want=%q", i, got, want)
		}
	}
	before, _ := a.terminal.screen.Size()
	if before <= 0 || len(conns[0].resized()) == 0 || len(conns[1].resized()) == 0 {
		t.Fatal("native views did not resize both streams")
	}
	tt.Frame()
	tt.Advance(30 * time.Millisecond)
	after, _ := a.terminal.screen.Size()
	// The card keeps one width, and a companion stacks below the primary,
	// so re-rendering keeps both native streams alive and sized.
	if after <= 0 || conns[1].isClosed() || conns[0].isClosed() {
		t.Fatalf("render %d -> %d pairClosed=%v", before, after, conns[1].isClosed())
	}
}
