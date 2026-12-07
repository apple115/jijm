package app

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/egoist/mygo/ui"
)

type deleteDialogInsets struct {
	panel  ui.Rect
	icon   ui.Rect
	title  ui.Rect
	impact ui.Rect
	hint   ui.Rect
	cancel ui.Rect
	remove ui.Rect
	ruleY  int
	ruleX0 int
	ruleX1 int
}

func deleteDialogTester(impact string, scale float32) *ui.Tester {
	a := New("")
	a.cfg.Theme = "light"
	a.confirmDialog = confirmDialogState{open: true, name: "新会话", impact: impact}
	tt := ui.NewTester(a.View, float32(1400), float32(900))
	tt.SetScale(scale)
	tt.Frame()
	return tt
}

func deleteDialogPanelText(tt *ui.Tester, panel ui.Rect, text string) (ui.Rect, bool) {
	for _, n := range tt.AccessAll() {
		b := n.Bounds
		if n.Role == ui.RoleText && n.Name == text &&
			b.X >= panel.X && b.Y >= panel.Y &&
			b.X+b.W <= panel.X+panel.W && b.Y+b.H <= panel.Y+panel.H {
			return b, true
		}
	}
	return ui.Rect{}, false
}

func deleteDialogPixelDiff(a, b color.RGBA) int {
	diff := func(x, y uint8) int {
		if x > y {
			return int(x - y)
		}
		return int(y - x)
	}
	d := diff(a.R, b.R)
	if g := diff(a.G, b.G); g > d {
		d = g
	}
	if bl := diff(a.B, b.B); bl > d {
		d = bl
	}
	return d
}

func deleteDialogRule(img *image.RGBA, panel ui.Rect) (y, x0, x1 int) {
	bg := img.RGBAAt(int(panel.X+6), int(panel.Y+6))
	best := 0
	for yy := int(panel.Y) + 2; yy < int(panel.Y+panel.H)-2; yy++ {
		first, last, count := -1, -1, 0
		for xx := int(panel.X) + 2; xx < int(panel.X+panel.W)-2; xx++ {
			if deleteDialogPixelDiff(img.RGBAAt(xx, yy), bg) > 8 {
				if first < 0 {
					first = xx
				}
				last = xx
				count++
			}
		}
		if count > best {
			best, y, x0, x1 = count, yy, first, last
		}
	}
	return y, x0, x1
}

func measureDeleteDialog(t *testing.T, impact string, scale float32) deleteDialogInsets {
	t.Helper()
	tt := deleteDialogTester(impact, scale)
	panel, ok := tt.AccessByRole(ui.RoleDialog, "")
	if !ok {
		t.Fatalf("impact %q scale %g: no dialog", impact, scale)
	}
	f := deleteDialogInsets{panel: panel.Bounds}
	lookup := func(name string) ui.Rect {
		n, ok := tt.AccessNamed(name)
		if !ok {
			t.Fatalf("impact %q scale %g: %s missing", impact, scale, name)
		}
		return n.Bounds
	}
	f.icon = lookup("confirm delete")
	f.hint = lookup("esc 关闭")
	f.cancel = lookup("cancel delete")
	f.remove = lookup("confirm delete action")
	var okTitle bool
	f.title, okTitle = deleteDialogPanelText(tt, f.panel, "新会话")
	if !okTitle {
		t.Fatalf("impact %q scale %g: title missing in panel", impact, scale)
	}
	if impact != "" {
		var okImpact bool
		f.impact, okImpact = deleteDialogPanelText(tt, f.panel, impact)
		if !okImpact {
			t.Fatalf("impact %q scale %g: impact line missing in panel", impact, scale)
		}
	}
	if scale == 1 {
		f.ruleY, f.ruleX0, f.ruleX1 = deleteDialogRule(tt.Image(), f.panel)
	}
	p := f.panel
	t.Logf("impact=%q scale=%g panel=(%.2f,%.2f %.2fx%.2f) right=%.2f bottom=%.2f",
		impact, scale, p.X, p.Y, p.W, p.H, p.X+p.W, p.Y+p.H)
	t.Logf("impact=%q scale=%g icon=(%.2f,%.2f %.2fx%.2f) title=(%.2f,%.2f %.2fx%.2f) impactRect=(%.2f,%.2f %.2fx%.2f)",
		impact, scale, f.icon.X, f.icon.Y, f.icon.W, f.icon.H,
		f.title.X, f.title.Y, f.title.W, f.title.H,
		f.impact.X, f.impact.Y, f.impact.W, f.impact.H)
	t.Logf("impact=%q scale=%g hint=(%.2f,%.2f %.2fx%.2f) cancel=(%.2f,%.2f %.2fx%.2f) delete=(%.2f,%.2f %.2fx%.2f) deleteRight=%.2f deleteBottom=%.2f",
		impact, scale, f.hint.X, f.hint.Y, f.hint.W, f.hint.H,
		f.cancel.X, f.cancel.Y, f.cancel.W, f.cancel.H,
		f.remove.X, f.remove.Y, f.remove.W, f.remove.H,
		f.remove.X+f.remove.W, f.remove.Y+f.remove.H)
	if scale == 1 {
		t.Logf("impact=%q scale=%g rule=(y=%d x=%d..%d width=%d)", impact, scale,
			f.ruleY, f.ruleX0, f.ruleX1, f.ruleX1+1-f.ruleX0)
	}
	return f
}

func deleteDialogNear(t *testing.T, label string, got, want, tolerance float32) {
	t.Helper()
	if d := float32(math.Abs(float64(got - want))); d > tolerance {
		t.Errorf("%s = %.2f, want %.2f (±%.2f), off by %.2f", label, got, want, tolerance, d)
	}
}

func checkDeleteDialogInsets(t *testing.T, impact string) {
	t.Helper()
	f := measureDeleteDialog(t, impact, 1)
	p := f.panel
	right, bottom := p.X+p.W, p.Y+p.H
	deleteDialogNear(t, "panel width", p.W, dialogWidthConfirm, 0.75)
	deleteDialogNear(t, "icon left", f.icon.X, p.X+20, 0.75)
	deleteDialogNear(t, "icon top", f.icon.Y, p.Y+20, 0.75)
	deleteDialogNear(t, "title left", f.title.X, p.X+20, 0.75)
	deleteDialogNear(t, "hint left", f.hint.X, p.X+20, 0.75)
	deleteDialogNear(t, "delete right", f.remove.X+f.remove.W, right-20, 0.75)
	deleteDialogNear(t, "delete bottom", f.remove.Y+f.remove.H, bottom-20, 0.75)
	if impact != "" {
		deleteDialogNear(t, "impact left", f.impact.X, p.X+20, 0.75)
	}
	deleteDialogNear(t, "cancel/delete top", f.cancel.Y, f.remove.Y, 0.75)
	deleteDialogNear(t, "cancel/delete height", f.cancel.H, f.remove.H, 0.75)
	cancelCenter := f.cancel.Y + f.cancel.H/2
	deleteCenter := f.remove.Y + f.remove.H/2
	hintCenter := f.hint.Y + f.hint.H/2
	deleteDialogNear(t, "hint/delete centerline", hintCenter, deleteCenter, 0.75)
	deleteDialogNear(t, "cancel/delete centerline", cancelCenter, deleteCenter, 0.75)
	deleteDialogNear(t, "rule left", float32(f.ruleX0), p.X+20, 0.75)
	deleteDialogNear(t, "rule right", float32(f.ruleX1+1), right-20, 0.75)
	deleteDialogNear(t, "rule width", float32(f.ruleX1+1-f.ruleX0), dialogWidthConfirm-40, 0.75)
	if f.ruleY < int(f.title.Y+f.title.H) || f.ruleY > int(f.hint.Y) {
		t.Errorf("rule y=%d outside the gap between title (%.2f..%.2f) and hint (%.2f)",
			f.ruleY, f.title.Y, f.title.Y+f.title.H, f.hint.Y)
	}
}

func TestDeleteDialogInsets(t *testing.T) {
	t.Run("without impact", func(t *testing.T) { checkDeleteDialogInsets(t, "") })
	t.Run("with impact", func(t *testing.T) { checkDeleteDialogInsets(t, deleteImpact(1, "聊天")) })
}

func TestDeleteDialogShots(t *testing.T) {
	if os.Getenv("JIJM_SHOTS") != "1" {
		t.Skip("set JIJM_SHOTS=1 to write the delete dialog screenshots")
	}
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the test source")
	}
	dir := filepath.Join(filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..")), "build", "delete-dialog-shots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, cs := range []struct {
		label  string
		impact string
	}{
		{"noimpact", ""},
		{"impact", deleteImpact(1, "聊天")},
	} {
		for _, scale := range []float32{1, 2} {
			tt := deleteDialogTester(cs.impact, scale)
			path := filepath.Join(dir, "after-"+cs.label+"-"+map[float32]string{1: "1x", 2: "2x"}[scale]+".png")
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, tt.Image()); err != nil {
				f.Close()
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}
