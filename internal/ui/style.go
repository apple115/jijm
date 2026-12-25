package ui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	ChatContentWidth float32 = 640

	BandHeight float32 = 42

	ChatHeaderHeight           = BandHeight
	ChatMessageGap     float32 = 10
	ChatTurnGap        float32 = 28
	ChatMessagePadding float32 = 20

	ChatGuideWidth float32 = 2
	ChatGuideInset float32 = 12

	ComposerBottomInset float32 = 12

	InspectorHeaderHeight float32 = 42

	ChatNavigationWidth float32 = 33

	ChatNavigationInset float32 = 10

	ChatNavigationMinHeight float32 = 260

	ChatSearchBarHeight float32 = 40

	RowHeightList float32 = 32

	RowHeightDense float32 = 28
)

var (
	LightAppearance = AppAppearance(ui.LightTheme())
	DarkAppearance  = AppAppearance(ui.DarkTheme())
)

const (
	PaperCanvas     = "#FFFFFF"
	PaperInspector  = "#FCFCFB"
	PaperSidebar    = "#FCFCFB"
	SidebarPaper    = "#FAFAF8"
	SandSubtle      = "#F4F4F1"
	SandSelected    = "#ECECE7"
	SandRowSelected = "#E2DFD7"
	InkPrimary      = "#1B1B18"
	InkSecondary    = "#67665F"
	InkTertiary     = "#95948C"
	HairlineSand    = "#E8E7E3"
	CrimsonMuji     = "#C4342F"
	JadeApple       = "#217A50"
	AmberWarn       = "#96620B"
)

func SidebarSelectedFill(t *ui.Theme) s.Color {
	if t.Dark {
		return t.SurfacePressed
	}
	return s.Hex(SandRowSelected)
}

func InkTertiaryColor(t *ui.Theme) s.Color {
	return t.TextMuted.Mix(t.Background, 0.30)
}

func UnreadDotColor(t *ui.Theme) s.Color {
	if t.Dark {
		return s.Hex("#70B8FF")
	}
	return s.Hex("#2D5B8E")
}

func HibernatedInkColor(t *ui.Theme) s.Color { return t.Text.Alpha(0.66) }

func HibernatedMutedColor(t *ui.Theme) s.Color { return t.TextMuted.Alpha(0.72) }

func AppAppearance(base *ui.Theme) *ui.Theme {
	t := *base
	t.FontSize = 15
	if t.Dark {

		t.Background = s.Hex("#111110")
		t.Surface = s.Hex("#191918")
		t.SurfaceHover = s.Hex("#222221")
		t.SurfacePressed = s.Hex("#2A2A28")
		t.Border = s.Hex("#31312E")
		t.Text = s.Hex("#EEEEEC")
		t.TextMuted = s.Hex("#B5B3AD")
		t.Accent = s.Hex("#EEEEEC")
		t.AccentHover = s.Hex("#B5B3AD")
		t.AccentPressed = s.Hex("#7C7B74")
		t.AccentText = s.Hex("#111110")
		t.Danger = s.Hex("#FF9592")
		t.Warning = s.Hex("#FFCA16")
		t.Success = s.Hex("#3DD68C")
		t.Selection = s.RGBA(238, 238, 236, 0.20)
		t.Focus = s.RGBA(238, 238, 236, 0.28)
	} else {
		t.Background = s.Hex(PaperCanvas)
		t.Surface = s.Hex(PaperSidebar)
		t.SurfaceHover = s.Hex(SandSubtle)
		t.SurfacePressed = s.Hex(SandSelected)
		t.Border = s.Hex(HairlineSand)
		t.Text = s.Hex(InkPrimary)
		t.TextMuted = s.Hex(InkSecondary)

		t.Accent = s.Hex(InkPrimary)
		t.AccentHover = s.Hex(InkSecondary)
		t.AccentPressed = s.Hex(InkTertiary)
		t.AccentText = s.Hex(PaperCanvas)
		t.Danger = s.Hex(CrimsonMuji)
		t.Warning = s.Hex(AmberWarn)
		t.Success = s.Hex(JadeApple)
		t.Selection = s.RGBA(27, 27, 24, 0.16)
		t.Focus = s.RGBA(27, 27, 24, 0.20)
	}

	t.ScrollbarWidth = 4
	t.ScrollbarStyle = ui.ScrollbarStyle{
		HoverWidth: 8,
		HoverZone:  14,
		Track:      t.Border,
		Thumb:      t.Border.Mix(t.TextMuted, 0.18),
		Hover:      t.Border.Mix(t.TextMuted, 0.45),
		Active:     t.Border.Mix(t.TextMuted, 0.72),
	}
	return &t
}

func InspectorSurface(t *ui.Theme) s.Color {
	if t.Dark {
		return t.Surface
	}
	return s.Hex(PaperInspector)
}

func RaisedSurface(t *ui.Theme) s.Color {
	if t.Dark {
		return t.Surface
	}
	return s.Hex(PaperCanvas)
}

func GroupSurface(t *ui.Theme) s.Color {
	if t.Dark {
		return t.Surface
	}
	return s.Hex(SandSubtle)
}

func ControlSurface(t *ui.Theme) s.Color {
	if t.Dark {
		return t.SurfaceHover
	}
	return s.Hex(SandSelected)
}

func ChatGuideColor(t *ui.Theme) s.Color {
	return t.Border.Mix(t.Background, 0.5)
}

func ChatErrorGuideColor(t *ui.Theme) s.Color {
	return t.Danger.Mix(t.Background, 0.2)
}

func ChatFailureSurface(t *ui.Theme) s.Color {
	return t.Danger.Mix(t.Background, 0.93)
}

func UserBubbleSurface(t *ui.Theme) s.Color {
	if t.Dark {
		return s.Hex("#232321")
	}
	return s.Hex("#F3F2ED")
}

func UserBubbleBorder(t *ui.Theme) s.Color {
	if t.Dark {
		return s.Hex("#353531")
	}
	return s.Hex("#E4E2DA")
}

func Hairline(color s.Color, vertical bool) ui.Element {
	line := ui.Box().Style(s.NoShrink(true))
	if vertical {
		line.Style(s.Width(1), s.Height(s.Fill))
	} else {
		line.Style(s.Height(1), s.Width(s.Fill))
	}
	return line.Draw(func(p *ui.Painter, r ui.Rect) {
		var path ui.Path
		if vertical {
			path.MoveTo(r.X+r.W/2, r.Y).LineTo(r.X+r.W/2, r.Y+r.H)
		} else {
			path.MoveTo(r.X, r.Y+r.H/2).LineTo(r.X+r.W, r.Y+r.H/2)
		}
		p.StrokePath(&path, 0.5, color)
	})
}

func SidebarAppearance(base *ui.Theme) *ui.Theme {
	t := *base
	t.Background = base.Surface
	if !base.Dark {

		t.Background = s.Hex(SidebarPaper)
		t.Surface = s.Hex(SidebarPaper)
	}

	t.Accent, t.AccentText = SidebarSelectedFill(base), base.Text
	return &t
}

func ActionInk(t *ui.Theme, hovered bool) s.Color {
	if hovered {
		return t.Text
	}
	return t.TextMuted.Mix(t.Text, 0.55)
}

func SettingsTextPrimary(t *ui.Theme) s.Color {
	if t.Dark {
		return t.Text
	}
	return s.Hex("#181818")
}

func SettingsTextSecondary(t *ui.Theme) s.Color {
	if t.Dark {
		return t.TextMuted
	}
	return s.Hex("#6A6A6A")
}

func SettingsAccent(t *ui.Theme) s.Color {
	if t.Dark {
		return s.Hex("#2997FF")
	}
	return s.Hex("#0071E3")
}

func SettingsSurface(t *ui.Theme) s.Color {
	if t.Dark {
		return t.Surface
	}
	return s.Hex("#F5F5F7")
}

func SettingsSurfaceHover(t *ui.Theme) s.Color {
	if t.Dark {
		return t.SurfaceHover
	}
	return s.Hex("#EBEBF0")
}

func MarginAttr(vals []float32) s.Attr {
	if len(vals) == 0 {
		return s.Margin(0)
	}
	return s.Margin(vals[0], vals[1:]...)
}

func ItemStagger(i int) s.Attr {
	return MenuItemMotion(i)
}

func ItemColorMotion() s.Attr {
	return s.Of(ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: scaled(100, Motion().Speed), Ease: ui.EaseOut},
		Colors:    true,
	}))
}

var MenuScrollbar = ui.ScrollbarStyle{MaxLengthRatio: 0.4}
