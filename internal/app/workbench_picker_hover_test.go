package app

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func workbenchPickerHoverFixture(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	a, tt := workbenchFixture(t)
	a.projects = append(a.projects, Project{ID: "p2", Name: "wechat-game", Path: "/code/wechat"})
	tt.Frame()
	if err := tt.Click("workbench project card"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	return a, tt
}

func TestWorkbenchPickerRowHoverIsVisible(t *testing.T) {
	_, tt := workbenchPickerHoverFixture(t)
	row := requireSidebarRect(t, tt, "project picker p2")
	tt.MoveTo(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	tt.Advance(120 * time.Millisecond)
	row = requireSidebarRect(t, tt, "project picker p2")
	img := tt.Image()
	hover := img.RGBAAt(int(row.X+3), int(row.Y+row.H/2))
	gutter := img.RGBAAt(int(row.X-3), int(row.Y+row.H/2))
	if !sidebarSameColor(hover, jui.LightAppearance.SurfaceHover) {
		t.Fatalf("hovered row = %v, want the hover fill %v", hover, jui.LightAppearance.SurfaceHover)
	}
	if hover == gutter {
		t.Fatalf("the hovered row and the popover around it are the same %v: no visible hover", hover)
	}
	if !sidebarSameColor(gutter, s.Hex(jui.PaperCanvas)) {
		t.Fatalf("popover background = %v, want the raised paper %v", gutter, s.Hex(jui.PaperCanvas))
	}
}

func TestWorkbenchPickerHoverShot(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the picker hover screenshot")
	}
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the test source")
	}
	dir := filepath.Join(filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..")),
		"build", "project-picker-shots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	_, tt := workbenchPickerHoverFixture(t)
	tt.SetScale(shotScale)
	row := requireSidebarRect(t, tt, "project picker p2")
	tt.MoveTo(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	tt.Frame()
	panel := requireSidebarRect(t, tt, "project picker")
	img := tt.Image()
	b := img.Bounds()
	pad := float32(16)
	x0 := max(int((panel.X-pad)*shotScale), b.Min.X)
	y0 := max(int((panel.Y-pad)*shotScale), b.Min.Y)
	x1 := min(int((panel.X+panel.W+pad)*shotScale), b.Max.X)
	y1 := min(int((panel.Y+panel.H+pad)*shotScale), b.Max.Y)
	f, err := os.Create(filepath.Join(dir, "hover.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img.SubImage(image.Rect(x0, y0, x1, y1))); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
