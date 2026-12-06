package ui

import (
	"testing"

	myui "github.com/egoist/mygo/ui"
)

func TestAppearanceKeepsControlBaseline(t *testing.T) {
	light := AppAppearance(myui.LightTheme())
	dark := AppAppearance(myui.DarkTheme())
	if light.FontSize != 13 || dark.FontSize != 13 {
		t.Fatalf("font size = %v/%v, want 13", light.FontSize, dark.FontSize)
	}
	if light.Accent != light.Text {
		t.Fatalf("light accent = %v, want the ink %v", light.Accent, light.Text)
	}
	if light.Background != myui.Hex(PaperCanvas) || dark.Background != myui.Hex("#111110") {
		t.Fatalf("backgrounds = %v/%v, want the palette's paper and graphite", light.Background, dark.Background)
	}
	if light.Danger != myui.Hex(CrimsonMuji) || light.Success != myui.Hex(JadeApple) {
		t.Fatalf("status inks = %v/%v, want crimson and jade", light.Danger, light.Success)
	}
}

func TestSidebarAppearanceKeepsSelectionNeutral(t *testing.T) {
	light := SidebarAppearance(myui.LightTheme())
	if light.Background != myui.Hex(SidebarPaper) || light.Surface != myui.Hex(SidebarPaper) {
		t.Fatalf("light sidebar = %v/%v, want its own paper", light.Background, light.Surface)
	}
	if light.Accent != myui.Hex(SandRowSelected) || light.AccentText != light.Text {
		t.Fatalf("light selection = %v/%v, want the soft sand and ink", light.Accent, light.AccentText)
	}
	dark := SidebarAppearance(myui.DarkTheme())
	if dark.Accent != dark.SurfacePressed {
		t.Fatalf("dark selection = %v, want the pressed surface %v", dark.Accent, dark.SurfacePressed)
	}
	if dark.Background != myui.DarkTheme().Surface {
		t.Fatalf("dark sidebar background = %v, want the base surface", dark.Background)
	}
}
