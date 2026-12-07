package app

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

// artboardSidebarFixture has one project, one chat and one run so every
// sidebar section draws.
func artboardSidebarFixture(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	a, chat, tt := composerFixture(t)
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/jijm"}}
	chat.meta.ProjectID = "p1"
	a.runs = []Run{{ID: "r1", Terminal: "t7", State: "working", Project: "p1", ChatID: chat.meta.ID}}
	return a, tt
}

func TestSettingsChoicesSpeakLabels(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.openSettings()
	tt := ui.NewTester(a.View, float32(900), float32(900))
	tt.Frame()
	for _, want := range []string{"Default (CLI default)", "Follow system"} {
		if !tt.HasText(want) {
			t.Fatalf("missing choice label %q: %q", want, tt.Texts())
		}
	}
}

func TestSettingsPathRowsShareOneLine(t *testing.T) {
	a := New("")
	a.settingsOpen = true
	tt := ui.NewTester(a.View, float32(900), float32(900))
	tt.Frame()
	settingsGoTo(t, tt, "paths")
	for _, row := range []struct{ input, browse, detect, reset string }{
		{"hc path", "browse hc", "detect hc", "reset hc"},
		{"claude path", "browse claude", "detect claude", "reset claude"},
	} {
		input, ok := tt.Find(row.input)
		if !ok {
			t.Fatalf("%s missing: %q", row.input, tt.Texts())
		}
		for _, label := range []string{row.browse, row.detect, row.reset} {
			b, ok := tt.Find(label)
			if !ok {
				t.Fatalf("%s missing: %q", label, tt.Texts())
			}
			center := b.Y + b.H/2
			if math.Abs(float64(center-(input.Y+input.H/2))) > 1 {
				t.Fatalf("%s is on another row than %s: %+v vs %+v", label, row.input, b, input)
			}
		}
	}
}

func TestSettingsFontRowsShowLivePreview(t *testing.T) {
	a := New("")
	a.settingsOpen = true
	tt := ui.NewTester(a.View, float32(900), float32(900))
	tt.Frame()
	settingsGoTo(t, tt, "appearance")
	for _, sample := range []string{"Aa 0123 · Interface", "Body preview: let the conversation lead", "$ hc server start · ok"} {
		if !tt.HasText(sample) {
			t.Fatalf("missing font preview %q: %q", sample, tt.Texts())
		}
	}
}

func TestComposerSendIsThePrimaryAction(t *testing.T) {
	_, tt := artboardSidebarFixture(t)
	tt.Frame()
	send, ok := tt.Find("send")
	if !ok || math.Abs(float64(send.W-26)) > 0.01 || math.Abs(float64(send.H-26)) > 0.01 {
		t.Fatalf("send = %+v, want 26x26: %q", send, tt.Texts())
	}
}
