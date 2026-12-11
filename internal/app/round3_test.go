package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func round3Rect(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok || r.W <= 0 || r.H <= 0 {
		t.Fatalf("missing usable %q: %+v", label, r)
	}
	return r
}
