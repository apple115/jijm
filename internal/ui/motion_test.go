package ui

import (
	"strings"
	"testing"
	"time"
)

func TestMotionDefaultsFollowPresets(t *testing.T) {
	d := MotionDefaults()
	if d.Speed != 1 || d.MenuSquash != 0.86 || d.MenuOffset != 6 || d.MenuBounceY != 1.45 {
		t.Fatalf("menu defaults = %+v", d)
	}
	if d.PanelScale != 0.94 || d.PanelDamping != 0.68 {
		t.Fatalf("panel defaults = %+v", d)
	}
	if d.PreviewScale != 0.78 || d.PreviewDamping != 26 {
		t.Fatalf("preview defaults = %+v", d)
	}
	if got := OvershootPercent(1.45); got < 6.5 || got > 6.7 {
		t.Fatalf("menu overshoot = %.2f%%, want about 6.6%%", got)
	}
	if got := OvershootPercent(2.2); got < 32 || got > 33 {
		t.Fatalf("max overshoot = %.2f%%, want about 33%%", got)
	}
}

func TestMotionResetAndSpeedScale(t *testing.T) {
	t.Cleanup(func() { UpdateMotion(func(v *MotionValues) { *v = MotionDefaults() }) })
	UpdateMotion(func(v *MotionValues) {
		v.Speed = 2
		v.MenuSquash = 0.5
		v.ListOffset = 20
	})
	if got := SpeedScale(360 * time.Millisecond); got != 180*time.Millisecond {
		t.Fatalf("speed 2 scaled 360ms to %v", got)
	}
	if !KindDirty(MotionMenu) || KindDirty(MotionPanel) {
		t.Fatal("dirty state wrong")
	}
	ResetMotion(MotionMenu)
	v := Motion()
	if v.MenuSquash != 0.86 || v.MenuOffset != 6 {
		t.Fatalf("menu reset = %+v", v)
	}
	if v.Speed != 2 || v.ListOffset != 20 {
		t.Fatalf("reset touched another kind or speed: %+v", v)
	}
	if !KindDirty(MotionList) {
		t.Fatal("list should still be dirty")
	}
}

func TestTokenSnippetCarriesCurrentValues(t *testing.T) {
	t.Cleanup(func() { UpdateMotion(func(v *MotionValues) { *v = MotionDefaults() }) })
	UpdateMotion(func(v *MotionValues) { v.MenuOffset = 11; v.PanelDamping = 0.55 })
	out := TokenSnippet()
	for _, want := range []string{"MenuOffset: 11", "PanelDamping: 0.55", "MotionValues{"} {
		if !strings.Contains(out, want) {
			t.Errorf("snippet missing %q:\n%s", want, out)
		}
	}
}

func TestPanelSpringOvershootsNearFivePercent(t *testing.T) {
	sp := PanelSpring(0.68)
	peak := 0.0
	peakAt := time.Duration(0)
	for i := 0; i <= 400; i++ {
		at := time.Duration(i) * time.Millisecond
		if v := sp.Progress(at); v > peak {
			peak, peakAt = v, at
		}
	}
	if peak < 1.03 || peak > 1.07 {
		t.Fatalf("panel spring peak %.4f, want about +5%%", peak)
	}
	if peakAt < 40*time.Millisecond || peakAt > 160*time.Millisecond {
		t.Fatalf("panel spring peak at %v", peakAt)
	}
}
