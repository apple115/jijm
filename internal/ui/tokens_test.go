package ui

import "testing"

func TestSpaceScaleIsFourBased(t *testing.T) {
	for _, step := range spaceScale {
		if step == SpaceTight {
			continue
		}
		if int32(step)%4 != 0 {
			t.Errorf("spacing token %v is not a multiple of 4", step)
		}
	}
}

func TestSnapToSpace(t *testing.T) {
	cases := map[float32]float32{
		-4: 0, 0: 0, 1: 2, 2: 2, 3: 4, 5: 4, 6: 8, 7: 8, 8: 8,
		10: 12, 14: 16, 18: 20, 22: 24, 30: 32, 100: 64,
	}
	for in, want := range cases {
		if got := SnapToSpace(in); got != want {
			t.Errorf("SnapToSpace(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestRadiusInsetIsConcentric(t *testing.T) {
	cases := []struct{ outer, inset, want float32 }{
		{16, 8, 8}, {12, 8, 4}, {24, 12, 12}, {12, 4, 8},
		{8, 8, 0}, {12, 20, 0}, {0, 8, 0},
		{999, 8, 999},
		{14, 6, 8}, // legacy off-scale inputs snap down onto the scale
		{12, 6, 4},
	}
	for _, c := range cases {
		if got := RadiusInset(c.outer, c.inset); got != c.want {
			t.Errorf("RadiusInset(%v, %v) = %v, want %v", c.outer, c.inset, got, c.want)
		}
	}
}

func TestControlTokensAlignWithRows(t *testing.T) {
	if ControlHeight != RowHeightList {
		t.Fatalf("ControlHeight = %v, want the list row height %v", ControlHeight, RowHeightList)
	}
	if TouchTargetMin < HitTargetDesktop {
		t.Fatalf("touch target %v must exceed desktop %v", TouchTargetMin, HitTargetDesktop)
	}
}
