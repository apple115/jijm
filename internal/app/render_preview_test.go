package app

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// previewChatImage supplies an in-memory attachment for interaction tests.
func previewChatImage(t *testing.T, name string, base color.RGBA) ChatImage {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: base.R + uint8(x*2),
				G: base.G + uint8(y*2),
				B: base.B,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	src, err := ui.DecodeImage(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return ChatImage{Name: name, MediaType: "image/png", Data: buf.Bytes(), Source: src}
}

// waitShellText waits for the emulator to consume the fake stream.
func waitShellText(t *testing.T, a *App, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if item := a.terminals.selected; item != nil {
			screen, ok := item.screen.(termScreen)
			if !ok {
				continue
			}
			if strings.Contains(string(screen.History()), want) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("shell never showed %q", want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestInspectorFilesFakeListingAndRead(t *testing.T) {
	a := New("")
	a.conn = hc.ConnStatus{RPC: hc.Connected, Events: hc.Connected}
	run := workingTerminal("t7", "jijm", "claude", "0123456789abcdef")
	run.Cwd = "/Users/apple115/Develop/jijm"
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{run}})
	a.selectRun("0123456789abcdef")
	a.git.open = true
	a.inspector.tab = inspectorFiles

	target, ok := a.filesTarget()
	if !ok {
		t.Fatal("the fake run has no files target")
	}
	fake := &fakeFilesRPC{
		execRes: okExec(".github/\n.git/\ndocs/\ninternal/\n.gitignore\n" +
			"README.md\ngo.mod\ngo.sum\nmain.go\n"),
		readText: "# jijm\n\nA native shell for hc workers.\n",
	}
	listReq := filesRequest{target: target, dir: target.root}
	list := fetchFiles(context.Background(), fake, listReq)
	if list.err != "" || len(list.entries) == 0 {
		t.Fatalf("fake listing = %+v", list)
	}
	fake.execRes = okExec(`{"text":"# jijm\n\nA native shell for hc workers.\n","size":39,"revision":"fixture"}`)
	fileReq := filesRequest{target: target, file: target.root + "/README.md"}
	file := fetchFiles(context.Background(), fake, fileReq)
	if file.err != "" || !strings.Contains(file.text, "# jijm") {
		t.Fatalf("fake file = %+v", file)
	}

	a.files.seq = 1
	a.files.req = filesRequest{seq: 1, target: target, dir: target.root}
	a.files.loading = true
	a.applyFilesResult(1, list)
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
}

// waitPosted runs posted UI results until cond holds.
func waitPosted(t *testing.T, posted <-chan func(), cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the terminal to attach")
		}
		select {
		case fn := <-posted:
			fn()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// waitTerminalText waits for the emulator to consume the fake stream.
func waitTerminalText(t *testing.T, a *App, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if screen, ok := a.terminal.screen.(termScreen); ok {
			if strings.Contains(string(screen.History()), want) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal never showed %q", want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
