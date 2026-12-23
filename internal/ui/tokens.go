package ui

// Design tokens: the single source of truth for spacing, corner radius and
// control geometry. Call sites take tokens (or RadiusInset/SnapToSpace)
// instead of writing bare numbers. Colour and motion tokens live with
// their themes in style.go and motion.go.
//
// The spacing scale is 4-based. SpaceTight (2) is the one sanctioned
// exception, reserved for compact inline gaps (icon-to-label, key-cap
// neighbours) where a full 4 would visibly loosen a row. Everything else
// snaps to a multiple of 4.
//
// Sanctioned non-scale values, by kind rather than by exception:
//   - hairlines: 0.5 strokes and 1px rules (see Hairline),
//   - typography: font sizes and line heights follow the type scale,
//   - BandHeight (42) and the traffic-light cluster spacing (6):
//     aligned to the macOS window controls,
//   - BandHeight (42): aligned to the macOS traffic lights,
//   - RadiusPill (999): fully round ends.
const (
	SpaceNone  float32 = 0
	SpaceTight float32 = 2
	Space4     float32 = 4
	Space8     float32 = 8
	Space12    float32 = 12
	Space16    float32 = 16
	Space20    float32 = 20
	Space24    float32 = 24
	Space32    float32 = 32
	Space40    float32 = 40
	Space48    float32 = 48
	Space64    float32 = 64
)

// spaceScale is every spacing step SnapToSpace may land on, ascending.
var spaceScale = [...]float32{
	SpaceNone, SpaceTight, Space4, Space8, Space12, Space16,
	Space20, Space24, Space32, Space40, Space48, Space64,
}

// SnapToSpace returns the nearest spacing token to v, ties rounding up.
// Values past either end clamp to the scale's end. It is the migration
// rule for legacy literals: 6 -> 8, 10 -> 12, 7 -> 8, 1 -> 2 (a gap of 1
// is a tight gap, never a scale step).
func SnapToSpace(v float32) float32 {
	if v <= SpaceNone {
		return SpaceNone
	}
	best := spaceScale[len(spaceScale)-1]
	bestDist := v - best
	if bestDist < 0 {
		bestDist = -bestDist
	}
	for _, step := range spaceScale {
		dist := v - step
		if dist < 0 {
			dist = -dist
		}
		if dist <= bestDist {
			best, bestDist = step, dist
		}
	}
	return best
}

// Corner radius tokens. Nested corners are not chosen freely: a child
// inset by p inside a parent cornered by RadiusOuter takes
// RadiusInset(RadiusOuter, p), so parallel edges stay parallel.
const (
	RadiusNone float32 = 0
	RadiusXS   float32 = 4
	RadiusSM   float32 = 8
	RadiusMD   float32 = 12
	RadiusLG   float32 = 16
	RadiusXL   float32 = 24
	RadiusPill float32 = 999
)

// RadiusInset is the concentric inner radius for a corner of outer inset
// by padding: outer-padding clamped at zero, snapped down to the radius
// scale (multiples of 4) so the result is itself a token value. A pill
// outer stays a pill at any inset a pill row actually uses.
func RadiusInset(outer, inset float32) float32 {
	if outer >= RadiusPill {
		return RadiusPill
	}
	r := outer - inset
	if r <= 0 {
		return RadiusNone
	}
	return float32(int32(r/RadiusXS) * int32(RadiusXS))
}

// Control geometry. Desktop controls share the list row's 32 (see
// RowHeightList in style.go); text inputs stand one step taller. Touch
// targets never go below TouchTargetMin on mobile-sized UI.
const (
	ControlHeight      = RowHeightList // 32: standard button, segmented track
	ControlHeightLarge = float32(36)   // text inputs
	HitTargetDesktop   = float32(28)   // smallest honest desktop click target
	TouchTargetMin     = float32(44)   // smallest touch target (Apple HIG)
)
