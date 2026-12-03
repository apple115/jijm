package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestWorkerConfirmUsesSharedDangerActions replaces the old icon-only
// inline row: the confirmation names 取消 and the danger verb, and the
// neutral cancel takes the initial focus.
func TestWorkerConfirmUsesSharedDangerActions(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, _, _ := workerTestApp(t, term)
	tt := ui.NewTester(a.View, 1200, 800)
	if err := tt.Click("run card fix-auth"); err != nil {
		t.Fatal(err)
	}
	// The card's panel opens with an animation; its controls have no
	// visible area until it settles.
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if err := tt.Click("more worker actions"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("结束 worker…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("结束") || !tt.HasText("取消") {
		t.Fatalf("kill confirmation is not labeled: %q", tt.Texts())
	}
	info, ok := tt.Access("cancel worker action")
	if !ok || !info.Focused {
		t.Fatalf("cancel is not focused first: %+v", info)
	}
	if err := tt.Click("cancel worker action"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.worker.confirm.runID != "" {
		t.Fatalf("cancel left the confirmation open: %+v", a.worker.confirm)
	}

	a.runs[0].State = "finished"
	tt.Frame()
	if err := tt.Click("more worker actions"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("移除 worker…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("移除") || !tt.HasText("取消") {
		t.Fatalf("remove confirmation is not labeled: %q", tt.Texts())
	}
}
