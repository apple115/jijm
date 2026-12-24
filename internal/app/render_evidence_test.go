package app

import (
	"image"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func renderEvidenceDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("JIJM_RENDER_OUT")
	if dir == "" {
		return ""
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create render directory %s: %v", dir, err)
	}
	return dir
}

func captureRenderEvidence(t *testing.T, dir, name string, tt *ui.Tester) {
	t.Helper()
	assertFrameNotBlank(t, tt.Image(), name)
	captureFramePNG(t, dir, name, tt)
}

func captureFramePNG(t *testing.T, dir, name string, tt *ui.Tester) {
	t.Helper()
	if dir == "" {
		return
	}
	data := framePNG(t, tt)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	t.Logf("wrote %s (%d bytes)", path, len(data))
}

func assertFrameNotBlank(t *testing.T, img *image.RGBA, name string) {
	t.Helper()
	if img == nil || img.Bounds().Empty() {
		t.Fatalf("%s: the tester rendered no frame", name)
	}
	if frameUniform(img) {
		t.Fatalf("%s: the rendered frame is one flat colour", name)
	}
}

func frameUniform(img *image.RGBA) bool {
	first := img.RGBAAt(img.Rect.Min.X, img.Rect.Min.Y)
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
		for x := img.Rect.Min.X; x < img.Rect.Max.X; x++ {
			if img.RGBAAt(x, y) != first {
				return false
			}
		}
	}
	return true
}
