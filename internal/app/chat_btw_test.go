package app

import (
	"context"
	"sync"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
)

type fakeBtwSession struct {
	mu          sync.Mutex
	turns       []string
	interrupted int
	closed      int
	events      chan claude.Message
}

func newFakeBtwSession() *fakeBtwSession {
	return &fakeBtwSession{events: make(chan claude.Message, 32)}
}

func (f *fakeBtwSession) Turn(_ context.Context, text string, _ ...claude.Image) error {
	f.mu.Lock()
	f.turns = append(f.turns, text)
	f.mu.Unlock()
	return nil
}

func (f *fakeBtwSession) Interrupt(_ context.Context) error {
	f.mu.Lock()
	f.interrupted++
	f.mu.Unlock()
	return nil
}

func (f *fakeBtwSession) SetModel(_ string, _ int) error { return nil }

func (f *fakeBtwSession) Close() error {
	f.mu.Lock()
	f.closed++
	f.mu.Unlock()
	return nil
}

func (f *fakeBtwSession) Events() <-chan claude.Message { return f.events }

func TestParseBtwCommand(t *testing.T) {
	cases := []struct {
		in     string
		wantQ  string
		wantOK bool
	}{
		{"/btw 看下 git diff", "看下 git diff", true},
		{"  /btw\n看下 claude.go  ", "看下 claude.go", true},
		{"/btw", "", true},
		{"/btwx foo", "", false},
		{"hello /btw", "", false},
	}
	for _, tc := range cases {
		gotQ, gotOK := parseBtwCommand(tc.in)
		if gotQ != tc.wantQ || gotOK != tc.wantOK {
			t.Errorf("parseBtwCommand(%q) = (%q, %v), want (%q, %v)", tc.in, gotQ, gotOK, tc.wantQ, tc.wantOK)
		}
	}
}

func TestChatBtwUIAndHostBackend(t *testing.T) {
	a := New("")
	c := a.active()
	c.btw.open = true
	c.btw.turns = []chatBtwTurn{
		{ID: "btw-1", Question: "看 git diff", Answer: "改了 2 个文件", Tools: []string{"Bash"}, Collapsed: true},
		{ID: "btw-2", Question: "退避时间多少？", Answer: "100ms 起步"},
	}

	// Verify UI renders floating card, collapsed turn, expand button, and /btw composer mode.
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			a.chatBtwCard()
			a.composer()
		})
	}, float32(900), float32(760))

	if _, ok := tt.Find("btw card"); !ok {
		t.Fatal("btw card not rendered")
	}
	if _, ok := tt.Find("btw collapsed turn"); !ok {
		t.Fatal("collapsed older turn not rendered")
	}
	if err := tt.Click("btw expand"); err != nil {
		t.Fatalf("click btw expand: %v", err)
	}
	if !c.btw.expanded {
		t.Fatal("expected btw.expanded=true after clicking expand")
	}
	if err := tt.Click("btw collapsed turn"); err != nil {
		t.Fatalf("click collapsed turn: %v", err)
	}
	if c.btw.turns[0].Collapsed {
		t.Fatal("expected turn #1 to expand on click")
	}
}
