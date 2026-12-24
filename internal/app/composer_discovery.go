package app

import (
	"fmt"
	"reflect"
	"strconv"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// composerPalettePlacement floats a palette above the composer, its start on
// the composer's own start.
var composerPalettePlacement = ui.Placement{Side: ui.SideTop, Align: style.Start}

// styleComposerPalette gives a floating palette its look: as wide as its box
// allows, and, when height is positive, no taller than the room above the
// composer.
func styleComposerPalette(panel ui.Element, label string, box ui.Element, maxWidth, height float32) {
	size := ui.Current().Size()
	boxSize := box.Size()
	attrs := []style.Attr{
		jui.PopoverMotion(),
		style.Margin(8, 0),
		style.Width(func() float32 {
			w := boxSize.Get().Width
			if w <= 0 {
				return maxWidth
			}
			return min(maxWidth, w)
		}),
		style.Padding(jui.Space8),
		style.Radius(jui.RadiusMD),
		style.Background(style.Palette.Background),
		style.BorderWidth(0.5),
		style.BorderColor(style.Palette.Border),
		style.Shadow(style.BoxShadow{X: 0, Y: 4, Blur: 16, Spread: 0, Color: style.RGBA(0, 0, 0, 0.16)}),
	}
	if height > 0 {
		attrs = append(attrs, style.Height(func() float32 {
			h := size.Get().Height
			if h <= 0 {
				h = 760
			}
			return min(height, max(100, h-boxSize.Get().Height-16))
		}))
	}
	panel.Key(label).Label(label).KeepFocus().Style(attrs...)
}

func (a *App) composerDiscoveryHeader(query, status string, pending bool, failure, retryLabel string, retry func()) {
	ui.Row().Style(style.Width(style.Fill), style.Height(36), style.NoShrink(true), style.Padding(jui.Space4, jui.Space8), style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
		ui.Icon(jui.IconSearch).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted)).Tooltip("↑ ↓ 选择；Enter / Tab 插入；Esc 关闭")
		ui.Text(query).Style(style.Font("monospace"), style.FontSize(textSize(textCode, 0)), style.SingleLine(true), style.MinWidth(0), style.Grow(1))
		ui.Text(status).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
		if pending {
			a.spinner(retryLabel+" loading", style.Palette.TextMuted)
		}
		if !pending {
			tip := "刷新"
			if failure != "" {
				tip = failure + "\n重试"
			}
			b := ui.ButtonBase().Key(retryLabel).KeepFocus().
				Style(style.Padding(jui.Space4), style.Radius(jui.RadiusXS), style.Hover(style.Background(style.Palette.SurfaceHover))).
				Label(retryLabel).Tooltip(tip)
			b.Children(func() { ui.Icon(jui.IconRefresh).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted)) })
			b.OnClick(func() {
				retry()
			})
		}
	})
}

func composerEmptyState(status, failure string) {
	ui.Row().Style(style.Width(style.Fill), style.Padding(jui.Space16, jui.Space12), style.Gap(jui.Space8)).Children(func() {
		glyph, tint := jui.IconSearch, style.Palette.TextMuted
		if failure != "" {
			glyph, tint, status = jui.IconAlert, style.Palette.Danger, failure
		}
		ui.Icon(glyph).Style(style.FontSize(12), style.TextColor(tint))
		ui.Text(status).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(tint), style.MinWidth(0), style.Grow(1), style.SingleLine(true)).Tooltip(status)
	})
}

func (a *App) composerCommandStatus(chat *chatState, count int) (string, bool) {
	c := ui.Current()
	s := a.chatCommands(chat)
	if !chat.commandsLoaded && s.err == "" {
		s.pending = true
		if s.started.IsZero() {
			s.started = c.Now()
		}
		left := composerCommandsTimeout - c.Now().Sub(s.started)
		if left <= 0 {
			s.pending, s.err = false, "命令加载超时"
		} else {
			c.After(min(left, time.Second), func() { a.publishUI() })
		}
	}
	if chat.commandsLoaded && s.err == "" {
		s.pending = false
	}
	switch {
	case s.err != "" && count > 0:
		return strconv.Itoa(count) + " 项缓存；" + s.err, false
	case s.err != "":
		return "加载失败", false
	case s.pending && count > 0:
		return strconv.Itoa(count) + " 项缓存，刷新中", true
	case s.pending:
		return "加载中", true
	case count == 0:
		return "无匹配命令", false
	default:
		return strconv.Itoa(count), false
	}
}

// composerFileKey routes the keys the mention list takes as it is open:
// Escape dismisses it, Up and Down move its choice, Enter and Tab insert.
func (a *App) composerFileKey(chat *chatState, k ui.TextKey) bool {
	s := &chat.composer.files
	if !s.open {
		if _, valid := composerMentionAt(k.Text(), len([]rune(k.Text())), len([]rune(k.Text()))); !valid || s.dismissed && k.Text() == s.dismissedDraft {
			return false
		}
	}
	switch k.Key {
	case ui.KeyEscape, ui.KeyUp, ui.KeyDown, ui.KeyEnter, ui.KeyTab:
		a.applyComposerFileKey(chat, k.Key)
		return true
	}
	return false
}

func (a *App) applyComposerFileKey(chat *chatState, key ui.Key) {
	s := &chat.composer.files
	if !s.open {
		return
	}
	switch key {
	case ui.KeyEscape:
		s.dismiss(a.draft)
	case ui.KeyUp, ui.KeyDown:
		s.cursor = stepComposerCursor(s.cursor, len(s.hits), key)
		s.reveal = true
	case ui.KeyEnter, ui.KeyTab:
		if len(s.hits) > 0 && s.loaded {
			a.chooseComposerFile(chat, s.hits[s.cursor])
		}
	}
	a.publishUI()
}

// composerFilesSnap is what the mention palette draws.
type composerFilesSnap struct {
	open    bool
	query   string
	loading bool
	loaded  bool
	limited bool
	err     string
	cursor  int
	reveal  bool
	root    string
	on      string
	hits    []filesHit
}

// composerDiscoveryPoll is the draft, the selection and the focus the
// mention list was last refreshed from, and the chips' own state.
type composerDiscoveryPoll struct {
	text      string
	start     int
	end       int
	focused   bool
	composing bool
	caps      string
}

// composerCapabilitiesSignature is what the composer's chip row shows of the
// chat, as one comparable string a frame compares.
func (a *App) composerCapabilitiesSignature(chat *chatState) string {
	s := a.chatCommands(chat)
	return fmt.Sprint(
		chat.meta.Model, chat.meta.Effort, chat.meta.Engine, chat.meta.Mode,
		chat.modelsLoaded, len(chat.models), chat.modelPending, chat.modelError,
		chat.currentModel,
		chat.effortPending, chat.effortError,
		chat.modePending, chat.modeError,
		chat.enginePending, chat.engineError, a.chatEngineCarry(chat),
		chat.commandsLoaded, len(chat.commands), s.err, s.pending, s.started.IsZero(),
	)
}

// pollComposerDiscovery refreshes the mention and slash lists when the
// draft, the caret or the focus moved, as the frame pass did, and reports
// whether what the composer shows changed.
func (a *App) pollComposerDiscovery(chat *chatState, in *ui.TextAreaElement, draft *ui.Signal[string], last *composerDiscoveryPoll) bool {
	cur := composerDiscoveryPoll{
		text:      draft.Peek(),
		focused:   in.Focused(),
		composing: in.Composing(),
		caps:      a.composerCapabilitiesSignature(chat),
	}
	cur.start, cur.end = in.TextSelection()
	if cur == *last {
		return false
	}
	if cur.text != last.text || cur.start != last.start || cur.end != last.end || cur.focused != last.focused || cur.composing != last.composing {
		a.refreshComposerFiles(chat, cur.text, cur.start, cur.end, cur.focused && !cur.composing)
		a.refreshSlash(chat, cur.text)
	}
	*last = cur
	return true
}

func (a *App) composerDiscoveryView(chat *chatState, in *ui.TextAreaElement, box ui.Element) {
	if chat == nil {
		return
	}
	draft := a.bindString(&a.draft)
	var last composerDiscoveryPoll
	ui.OnFrame(func(ui.Frame) bool {
		if ui.Untrack(func() bool { return a.pollComposerDiscovery(chat, in, draft, &last) }) {
			a.publishUI()
		}
		return true
	})
	a.composerSlashView(chat, in, box)
	files := &chat.composer.files

	snap := selFunc(a, func() composerFilesSnap {
		s := &chat.composer.files
		return composerFilesSnap{
			open:    s.open,
			query:   s.query,
			loading: s.loading,
			loaded:  s.loaded,
			limited: s.limited,
			err:     s.err,
			cursor:  s.cursor,
			reveal:  s.reveal,
			root:    s.target.Root,
			on:      s.target.On,
			hits:    append([]filesHit(nil), s.hits...),
		}
	}, func(x, y composerFilesSnap) bool { return reflect.DeepEqual(x, y) })
	open := sel(a, func() bool { return chat.composer.files.open })
	ui.Show(open, func() {
		ui.AttachTo(box, composerPalettePlacement, func(panel ui.Element) {
			styleComposerPalette(panel, "file palette", box, 520, 260)
			panel.OnPressOutside(func() {
				files.dismiss(a.draft)
				a.publishUI()
			})
			panel.OverlayShortcut(0, ui.KeyEscape, func() {
				files.dismiss(a.draft)
				a.publishUI()
			})
			ui.Dynamic(func() {
				v := snap.Get()
				if !v.open {
					return
				}
				status := strconv.Itoa(len(v.hits))
				switch {
				case v.loading:
					status = "搜索中"
				case v.err != "":
					status = "搜索失败"
				case v.limited:
					status += "+"
				case len(v.hits) == 0:
					status = "无匹配文件"
				}
				a.composerDiscoveryHeader("@"+v.query, status, v.loading, v.err, "retry file search", func() {
					chat.composer.restoreFocus = true
					if target, ok := a.composerFileTarget(chat); ok && target == files.target {
						a.searchComposerFiles(chat)
					}
					a.publishUI()
				})
				if v.root != "" {
					machine := v.on
					if machine == "" {
						machine = "local"
					}
					ui.Text(machine+":"+v.root).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Margin(0, 8, 6, 8)).Tooltip(machine + ":" + v.root)
				}
				ui.ScrollView().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).ScrollbarStyle(jui.MenuScrollbar).Children(func() {
					if len(v.hits) == 0 {
						composerEmptyState(status, v.err)
					}
					for i, hit := range v.hits {
						rowStyle := []style.Attr{style.Width(style.Fill), style.Height(34), style.Padding(jui.Space8, jui.Space12), style.Gap(jui.Space8), style.Radius(jui.RadiusSM), jui.ItemColorMotion()}
						if i == v.cursor {
							rowStyle = append(rowStyle, style.Background(style.Palette.SurfaceHover))
						} else {
							rowStyle = append(rowStyle, style.Hover(style.Background(style.Palette.SurfaceHover)))
						}
						row := ui.ButtonBase().Key(hit.Path).KeepFocus().Style(rowStyle...).
							Label("file reference " + hit.Name).Tooltip(hit.Path)
						row.Children(func() {
							ui.Icon(jui.IconFile).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
							ui.Text(hit.Name).Style(style.Font("monospace"), style.FontSize(textSize(textCode, 0)), style.SingleLine(true), style.MinWidth(0), style.Grow(1))
						})
						if i == v.cursor && v.reveal {
							row.ScrollIntoView(ui.ScrollIntoViewOptions{})
						}
						row.OnClick(func() {
							if v.loaded {
								a.chooseComposerFile(chat, hit)
							}
						})
					}
				})
				files.reveal = false
			})
		})
	})
}

func (a *App) chooseComposerFile(chat *chatState, hit filesHit) {
	s := &chat.composer.files
	target, ok := a.composerFileTarget(chat)
	current := a.bindString(&a.draft).Peek()
	if a.active() != chat || !ok || target != s.target || chat.generation != s.generation || current != s.draft || !filesInside(target.Root, hit.Path) {
		return
	}
	draft, caret := insertComposerFile(current, s.mention, target, hit)
	a.draft, chat.draft = draft, draft
	a.bindString(&a.draft).Set(draft)
	chat.composer.caret, chat.composer.setCaret, chat.composer.restoreFocus = caret, true, true
	s.dismiss(draft)
	a.publishUI()
}
