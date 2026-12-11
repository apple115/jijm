package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

const dialogBPath = "/home/dev/work/jijm"

func requireDialogBounds(t *testing.T, tt *ui.Tester, dialog string, labels ...string) {
	t.Helper()
	panel, ok := tt.Find(dialog)
	if !ok || panel.W <= 0 || panel.H <= 0 {
		t.Fatalf("missing panel %s: %+v", dialog, panel)
	}
	for _, label := range labels {
		r, ok := tt.Find(label)
		if !ok || r.W <= 0 || r.H <= 0 || r.X < panel.X || r.Y < panel.Y ||
			r.X+r.W > panel.X+panel.W+1 || r.Y+r.H > panel.Y+panel.H+1 {
			t.Errorf("%s leaves %s: control=%+v panel=%+v", label, dialog, r, panel)
		}
	}
}
