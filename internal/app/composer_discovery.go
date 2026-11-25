package app

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

func composerDiscoveryPanel(c *ui.Context, label string, box ui.Element, height float32) ui.Element {
	t := c.Theme()
	return ui.Column(c.Key(label)).Label(label).KeepFocus().
		AttachTo(box, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(8, 0).
		Width(min(520, box.Bounds().W)).Height(min(height, max(100, box.Bounds().Y-16))).Padding(6).Radius(10).
		Background(t.Background).BorderWidth(0.5).BorderColor(t.Border).
		Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.16))
}

func (a *App) composerDiscoveryHeader(c *ui.Context, query, status string, pending bool, failure, retryLabel string, retry func()) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(36).Shrink(0).Padding(3, 8).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconSearch).FontSize(12).TextColor(t.TextMuted).Tooltip("↑ ↓ 选择；Enter / Tab 插入；Esc 关闭")
		ui.Text(c, query).Font("monospace").FontSize(textSize(textCode, 0)).SingleLine().MinWidth(0).Grow(1)
		ui.Text(c, status).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
		if pending {
			a.spinner(c, retryLabel+" loading", t.TextMuted)
		}
		if !pending {
			tip := "刷新"
			if failure != "" {
				tip = failure + "\n重试"
			}
			b := ui.ButtonBase(c.Key(retryLabel)).KeepFocus().Padding(5).Radius(5).Label(retryLabel).Tooltip(tip)
			b.Children(func() { ui.Icon(c, iconRefresh).FontSize(12).TextColor(t.TextMuted) })
			if b.Hovered() {
				b.Background(t.SurfaceHover)
			}
			if b.Clicked() {
				retry()
			}
		}
	})
}

func composerEmptyState(c *ui.Context, status, failure string) {
	t := c.Theme()
	ui.Row(c).FillWidth().Padding(14, 10).Gap(8).Children(func() {
		glyph, tint := iconSearch, t.TextMuted
		if failure != "" {
			glyph, tint, status = iconAlert, t.Danger, failure
		}
		ui.Icon(c, glyph).FontSize(12).TextColor(tint)
		ui.Text(c, status).FontSize(textSize(textInterface, 0)).TextColor(tint).MinWidth(0).Grow(1).SingleLine().Tooltip(status)
	})
}

func (a *App) composerCommandStatus(c *ui.Context, chat *chatState, count int) (string, bool) {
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
			c.After(min(left, time.Second))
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

// TextKey has no caret API, and an Element expires between frames. Queue just
// the keys and apply them against the editor's selection in the next build.
func (a *App) composerFileKey(chat *chatState, k ui.TextKey) bool {
	s := &chat.composer.files
	if !s.open {
		if _, valid := composerMentionAt(k.Text(), len([]rune(k.Text())), len([]rune(k.Text()))); !valid || s.dismissed && k.Text() == s.dismissedDraft {
			return false
		}
	}
	switch k.Key {
	case ui.KeyEscape, ui.KeyUp, ui.KeyDown, ui.KeyEnter, ui.KeyTab:
		s.keys = append(s.keys, int(k.Key))
		return true
	}
	return false
}

func (a *App) composerDiscoveryView(c *ui.Context, chat *chatState, in, box ui.Element) {
	if chat == nil {
		return
	}
	a.composerSlashView(c, chat, in, box)
	s := &chat.composer.files
	start, end := in.TextSelection()
	a.refreshComposerFiles(chat, a.draft, start, end, in.Focused() && !in.Composing())
	keys := s.keys
	s.keys = nil
	for _, key := range keys {
		if !s.open {
			break
		}
		switch ui.Key(key) {
		case ui.KeyEscape:
			s.dismiss(a.draft)
		case ui.KeyUp, ui.KeyDown:
			s.cursor = stepComposerCursor(s.cursor, len(s.hits), ui.Key(key))
			s.reveal = true
		case ui.KeyEnter, ui.KeyTab:
			if len(s.hits) > 0 && s.loaded {
				a.chooseComposerFile(chat, s.hits[s.cursor])
			}
		}
	}
	if !s.open {
		return
	}
	t := c.Theme()
	ui.Overlay(c, func() {
		panel := composerDiscoveryPanel(c, "file palette", box, 260)
		panel.Children(func() {
			status := strconv.Itoa(len(s.hits))
			switch {
			case s.loading:
				status = "搜索中"
			case s.err != "":
				status = "搜索失败"
			case s.limited:
				status += "+"
			case len(s.hits) == 0:
				status = "无匹配文件"
			}
			a.composerDiscoveryHeader(c, "@"+s.query, status, s.loading, s.err, "retry file search", func() {
				chat.composer.restoreFocus = true
				if target, ok := a.composerFileTarget(chat); ok && target == s.target {
					a.searchComposerFiles(chat)
				}
			})
			if s.target.Root != "" {
				machine := s.target.On
				if machine == "" {
					machine = "local"
				}
				ui.Text(c, machine+":"+s.target.Root).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().
					Margin(0, 8, 6, 8).Tooltip(machine + ":" + s.target.Root)
			}
			ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
				if len(s.hits) == 0 {
					composerEmptyState(c, status, s.err)
				}
				for i, hit := range s.hits {
					row := ui.ButtonBase(c.Key(hit.Path)).KeepFocus().FillWidth().Height(34).Padding(8, 10).Gap(8).Radius(6).
						Label("file reference " + hit.Name).Tooltip(hit.Path)
					if i == s.cursor || row.Hovered() {
						row.Background(t.SurfaceHover)
					}
					row.Children(func() {
						ui.Icon(c, iconFile).FontSize(12).TextColor(t.TextMuted)
						ui.Text(c, hit.Name).Font("monospace").FontSize(textSize(textCode, 0)).SingleLine().MinWidth(0).Grow(1)
					})
					if i == s.cursor && s.reveal {
						row.ScrollIntoView()
					}
					if row.Clicked() && s.loaded {
						a.chooseComposerFile(chat, hit)
					}
				}
			})
			s.reveal = false
		})
		if panel.PressedOutside() {
			s.dismiss(a.draft)
		}
	})
}

func (a *App) chooseComposerFile(chat *chatState, hit filesHit) {
	s := &chat.composer.files
	target, ok := a.composerFileTarget(chat)
	if a.active() != chat || !ok || target != s.target || chat.generation != s.generation || a.draft != s.draft || !filesInside(target.Root, hit.Path) {
		return
	}
	draft, caret := insertComposerFile(a.draft, s.mention, target, hit)
	a.draft, chat.draft = draft, draft
	chat.composer.caret, chat.composer.setCaret, chat.composer.restoreFocus = caret, true, true
	s.dismiss(draft)
}

// Used by the toolbar as well as typing @; no path needs to be typed manually.
func (a *App) composerFileButton(c *ui.Context, chat *chatState) {
	if chat == nil {
		return
	}
	b := ui.ButtonBase(c.Key("reference file")).KeepFocus().Padding(5).Radius(6).Label("reference file").Tooltip("引用项目文件（@）")
	b.Children(func() { ui.Icon(c, iconFile).FontSize(13).TextColor(c.Theme().TextMuted) })
	if b.Hovered() {
		b.Background(c.Theme().SurfaceHover)
	}
	if b.Clicked() {
		if a.draft != "" && !strings.HasSuffix(a.draft, " ") && !strings.HasSuffix(a.draft, "\n") {
			a.draft += " "
		}
		a.draft += "@"
		chat.draft = a.draft
		chat.composer.caretEnd, chat.composer.restoreFocus = true, true
	}
}
