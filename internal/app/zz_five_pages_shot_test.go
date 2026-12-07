package app

import (
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestZZFivePagesShots(t *testing.T) {
	for _, shot := range []struct {
		path string
		w, h int
	}{
		{"/tmp/jijm-settings-5pages-1528x960-light.png", 1528, 960},
		{"/tmp/jijm-settings-5pages-900x900-light.png", 900, 900},
		{"/tmp/jijm-settings-5pages-820x520-light.png", 820, 520},
	} {
		settingsFile(t)
		a := managementFixture("settings", "light")
		a.openSettings()
		tt := ui.NewTester(a.View, float32(shot.w), float32(shot.h))
		tt.Frame()
		f, err := os.Create(shot.path)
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
