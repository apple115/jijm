package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestChatStatusSubtitleColorKeepsBaseAccent proves the sidebar's neutral
// selection remap does not bleed into status ink: 等你 stays the base theme's
// accent under both themes, 异常 keeps the danger ink, and everything else is
// secondary.
func TestChatStatusSubtitleColorKeepsBaseAccent(t *testing.T) {
	a := New("")
	a.sidebarAccent = lightAppearance.Accent
	themes := map[string]*ui.Theme{
		"base":    lightAppearance,
		"sidebar": sidebarAppearance(lightAppearance),
	}
	for name, theme := range themes {
		if got := a.chatStatusSubtitleColor(theme, "等你批准"); got != lightAppearance.Accent {
			t.Errorf("%s: 等你 ink = %v, want the base accent %v", name, got, lightAppearance.Accent)
		}
		if got := a.chatStatusSubtitleColor(theme, "异常：测试失败"); got != lightAppearance.Danger {
			t.Errorf("%s: 异常 ink = %v, want danger %v", name, got, lightAppearance.Danger)
		}
		if got := a.chatStatusSubtitleColor(theme, "进行中 · 修登录"); got != lightAppearance.TextMuted {
			t.Errorf("%s: neutral ink = %v, want %v", name, got, lightAppearance.TextMuted)
		}
	}

	// An App that never drew its sidebar has no recorded accent; the theme's
	// own accent is the safe fallback.
	unset := New("")
	if got := unset.chatStatusSubtitleColor(lightAppearance, "等你批准"); got != lightAppearance.Accent {
		t.Errorf("unset accent fallback = %v, want %v", got, lightAppearance.Accent)
	}
}
