package ui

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

var spaceScale = [...]float32{
	SpaceNone, SpaceTight, Space4, Space8, Space12, Space16,
	Space20, Space24, Space32, Space40, Space48, Space64,
}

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

const (
	RadiusNone float32 = 0
	RadiusXS   float32 = 4
	RadiusSM   float32 = 8
	RadiusMD   float32 = 12
	RadiusLG   float32 = 16
	RadiusXL   float32 = 24
	RadiusPill float32 = 999
)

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

const (
	ControlHeight      = RowHeightList
	ControlHeightLarge = float32(36)
	HitTargetDesktop   = float32(28)
	TouchTargetMin     = float32(44)
)
