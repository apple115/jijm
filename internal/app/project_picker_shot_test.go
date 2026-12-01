package app

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// The project picker's evidence frame: the real workbench view offscreen,
// cropped to the popup and its anchor. It writes into the repository, so it
// runs only when JIJM_SHOTS=1.
func TestProjectPickerShot(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the project picker screenshot")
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

	_, tt, _, _, _ := sidebarRefreshFixture(t)
	tt.SetScale(shotScale)
	if err := tt.Click("sidebar all projects"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	panel, ok := tt.Find("project picker")
	if !ok {
		t.Fatalf("the picker did not open: %q", tt.Texts())
	}
	img := tt.Image()
	b := img.Bounds()
	pad := float32(16)
	x0 := max(int((panel.X-pad)*shotScale), b.Min.X)
	y0 := max(int((panel.Y-pad)*shotScale), b.Min.Y)
	x1 := min(int((panel.X+panel.W+pad)*shotScale), b.Max.X)
	y1 := min(int((panel.Y+panel.H+pad)*shotScale), b.Max.Y)
	f, err := os.Create(filepath.Join(dir, "project-picker.png"))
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
	t.Logf("project picker: %v", panel)
}
