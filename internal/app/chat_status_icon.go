package app

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

// Chat status is two independent layers (see design/status-line-icons.md):
// the status layer (this file's chatStatusIndicator) says whether a chat is
// running or needs the person, and the tool layer (chatToolIconKind) says
// which tool the agent is waiting on. A running row composes the two: the
// ring belongs to the status layer, the centred glyph to the tool layer.
// The glyph never rotates; only the arc does.

// dims shared by every surface that shows a chat status.
const (
	chatStatusSlot    = 20.0
	chatStatusGlyphPx = 14.0
	chatToolGlyphPx   = 11.0
	chatBrandGlyphPx  = 14.0
)

type chatStatusView struct {
	activity chatRowActivity
	working  bool
	tool     chatRowToolIconKind
}

func (a *App) chatStatusViewFor(chat *chatState) chatStatusView {
	if chat == nil {
		return chatStatusView{activity: chatRowIdle, tool: chatRowToolIconNone}
	}
	activity, _ := a.chatActivityFor(chat)
	view := chatStatusView{activity: activity, tool: chatRowToolIconNone}
	if activity == chatRowWorking || a.remoteChatWorking(chat) {
		view.working = true
		view.tool = runningChatToolIcon(chat)
	}
	return view
}

// chatStatusGlyph maps the non-running states to a line icon plus its
// semantic colour. Running is rendered by the ring, idle by nothing.
func chatStatusGlyph(activity chatRowActivity) (*ui.SVG, s.Color, bool) {
	switch activity {
	case chatRowBlocked:
		return jui.IconPause, s.Palette.Warning, true
	case chatRowApproval:
		return jui.IconLock, s.Palette.Warning, true
	case chatRowQuestion:
		return jui.IconHelp, s.Palette.Danger, true
	case chatRowError:
		return jui.IconAlert, s.Palette.Danger, true
	}
	return nil, s.Color{}, false
}

// chatToolGlyph maps the tool layer to a glyph, its tint and its size.
// Line glyphs stay in muted ink; language marks keep their identity colour.
func chatToolGlyph(kind chatRowToolIconKind) (*ui.SVG, s.Color, float32, bool) {
	dark := ui.Current().Theme().Dark
	muted := s.Palette.TextMuted
	switch kind {
	case chatRowToolIconPrompt:
		return jui.IconShell, muted, chatToolGlyphPx, true
	case chatRowToolIconCode:
		return jui.IconCode, muted, chatToolGlyphPx, true
	case chatRowToolIconPython:
		c := s.Hex("#3776AB")
		if dark {
			c = s.Hex("#7FB3E0")
		}
		return jui.IconPython, c, chatBrandGlyphPx, true
	case chatRowToolIconGo:
		c := s.Hex("#00ADD8")
		if dark {
			c = s.Hex("#4DD0E1")
		}
		return jui.IconGo, c, chatBrandGlyphPx, true
	case chatRowToolIconRust:
		return jui.IconRust, s.Palette.Text, chatBrandGlyphPx, true
	case chatRowToolIconNode:
		c := s.Hex("#5FA04E")
		if dark {
			c = s.Hex("#8CC084")
		}
		return jui.IconNodeJS, c, chatBrandGlyphPx, true
	case chatRowToolIconZig:
		c := s.Hex("#F7A41D")
		if dark {
			c = s.Hex("#FFB84D")
		}
		return jui.IconZig, c, chatBrandGlyphPx, true
	case chatRowToolIconRuby:
		c := s.Hex("#CC342D")
		if dark {
			c = s.Hex("#F0645A")
		}
		return jui.IconRuby, c, chatBrandGlyphPx, true
	case chatRowToolIconSwift:
		c := s.Hex("#F05138")
		if dark {
			c = s.Hex("#FF8A75")
		}
		return jui.IconSwift, c, chatBrandGlyphPx, true
	case chatRowToolIconRead:
		return jui.IconFileText, muted, chatToolGlyphPx, true
	case chatRowToolIconSearch:
		return jui.IconSearch, muted, chatToolGlyphPx, true
	case chatRowToolIconEdit:
		return jui.IconPencil, muted, chatToolGlyphPx, true
	case chatRowToolIconWeb:
		return jui.IconGlobe, muted, chatToolGlyphPx, true
	case chatRowToolIconBot:
		return jui.IconBot, muted, chatToolGlyphPx, true
	case chatRowToolIconPlan:
		return jui.IconClipboard, muted, chatToolGlyphPx, true
	case chatRowToolIconClock:
		return jui.IconClock, muted, chatToolGlyphPx, true
	case chatRowToolIconUnknown:
		return jui.IconActivity, muted, chatToolGlyphPx, true
	}
	return nil, s.Color{}, 0, false
}

// chatEngineGlyph maps the agent running a chat to its small mark.
// Brand glyphs keep a tinted identity colour so they stay tellable apart
// at title size; Pi is a plain pi drawn in ink.
func chatEngineGlyph(id string, dark bool) (*ui.SVG, s.Color, bool) {
	switch chatEngineMarkOf(id) {
	case chatEngineMarkPi:
		return jui.IconPi, s.Palette.Text, true
	case chatEngineMarkCodex:
		c := s.Hex("#5061F7")
		if dark {
			c = s.Hex("#8B9BFF")
		}
		return jui.IconCodex, c, true
	case chatEngineMarkAgy:
		c := s.Hex("#4285F4")
		if dark {
			c = s.Hex("#7AA7FF")
		}
		return jui.IconAntigravity, c, true
	}
	c := s.Hex("#D97757")
	if dark {
		c = s.Hex("#E8917A")
	}
	return jui.IconClaude, c, true
}

// chatEngineIcon renders the running agent's mark beside a chat title.
func chatEngineIcon(id string, size float32) {
	glyph, color, ok := chatEngineGlyph(id, ui.Current().Theme().Dark)
	if !ok {
		return
	}
	// LobeHub's Pi/Codex/Antigravity marks fill their box edge to edge
	// while Claude Code's carries padding, so scale the full-bleed ones
	// down to the same optical height as the surrounding text.
	switch chatEngineMarkOf(id) {
	case chatEngineMarkPi:
		size *= 0.8
	case chatEngineMarkCodex:
		size *= 0.85
	case chatEngineMarkAgy:
		size *= 0.9
	}
	name := chatEngineNameOf(id)
	ui.Icon(glyph).Style(s.FontSize(size), s.TextColor(color), s.NoShrink(true)).Label("chat engine icon").Tooltip(name)
}

// effortBarsLevel maps a reasoning-effort value to a count of filled
// bars on a four-step scale (0 inherits/no fill, 4 is full). xhigh and
// max share the full step; the exact name stays in the chip's tooltip.
// Unknown catalog values fill two.
func effortBarsLevel(effort string) int {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "", "none", "inherit":
		return 0
	case "minimal", "low":
		return 1
	case "medium":
		return 2
	case "high":
		return 3
	case "xhigh", "max":
		return 4
	default:
		return 2
	}
}

// effortBarsGlyphs are the five states of the four-step effort scale:
// four ascending bars, filled up to the level; unfilled bars stay at
// quarter opacity so the scale itself remains visible.
var effortBarsGlyphs = buildEffortBarsGlyphs()

func buildEffortBarsGlyphs() [5]*ui.SVG {
	var glyphs [5]*ui.SVG
	heights := [4]float64{5, 8.5, 12, 15.5}
	for level := range glyphs {
		var sb strings.Builder
		sb.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">`)
		for i, h := range heights {
			x := 2.3 + float64(i)*5.2
			opacity := ""
			if i >= level {
				opacity = ` fill-opacity="0.25"`
			}
			fmt.Fprintf(&sb, `<rect x="%.1f" y="%.1f" width="3.8" height="%.1f" rx="1.9" fill="currentColor"%s/>`, x, 19.75-h, h, opacity)
		}
		sb.WriteString("</svg>")
		glyphs[level] = icon(sb.String())
	}
	return glyphs
}

// effortBarsIcon renders the reasoning-effort level as ascending bars;
// the exact level name stays in the chip's tooltip.
func effortBarsIcon(effort string, size float32) {
	ui.Icon(effortBarsGlyphs[effortBarsLevel(effort)]).Style(s.FontSize(size), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)).Label("effort level icon")
}

// chatStatusIndicator renders the trailing status slot of a chat row:
// a rotating ring (with the tool glyph centred when one is running) for
// working chats, a single line glyph for the states that need the person,
// and nothing for idle chats.
func chatStatusIndicator(label string, view chatStatusView, tip string) {
	if view.working {
		chatWorkingRing(label, view.tool, tip)
		return
	}
	glyph, color, ok := chatStatusGlyph(view.activity)
	if !ok {
		return
	}
	ui.Box().Label(label).Tooltip(tip).Style(
		s.Width(chatStatusSlot), s.Height(chatStatusSlot), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Icon(glyph).Style(s.FontSize(chatStatusGlyphPx), s.TextColor(color))
	})
}

// chatWorkingRing is the status layer's running mark: a rotating arc
// only (no static track — a full circle behind the arc reads as two
// things turning). The tool glyph, when present, is a sibling of the arc
// and never rotates with it.
func chatWorkingRing(label string, tool chatRowToolIconKind, tip string) {
	if tip == "" {
		tip = i18n.T("Running", "运行中")
	}
	color := s.Palette.Success
	box := ui.Box().Label(label).Tooltip(tip).Style(
		s.Position(s.Relative), s.Width(chatStatusSlot), s.Height(chatStatusSlot), s.Radius(chatStatusSlot/2), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center))
	box.Children(func() {
		ui.Box().Label(label+" arc").Style(
			s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(chatStatusSlot), s.Height(chatStatusSlot),
			s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			arc := ui.Icon(jui.IconLoader).Style(s.FontSize(chatStatusSlot-1), s.TextColor(color))
			if !ui.Untrack(func() bool { return ui.Current().Preferences().ReduceMotion }) {
				turn := ui.Loop(time.Second, ui.Linear)
				arc.Style(s.Rotate(func() float32 { return turn.Get() * 360 }))
			}
		})
		if glyph, glyphColor, size, ok := chatToolGlyph(tool); ok {
			ui.Box().Label(label+" tool").Style(
				s.Position(s.Absolute), s.Left(3), s.Top(3), s.Width(chatStatusSlot-6), s.Height(chatStatusSlot-6),
				s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Icon(glyph).Style(s.FontSize(size), s.TextColor(glyphColor))
			})
		}
	})
}
