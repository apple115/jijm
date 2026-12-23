package app

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// pathPickerViewState is the picker's live List selection: the chosen row's
// path, recreated for each visit so a reused state never shows another
// listing's choice.
type pathPickerViewState struct {
	chosen *ui.Signal[string]
}

// pathField draws a path the person may not type: a leading glyph, a
// read-only display whose tooltip carries the whole path, and the browse
// button that opens the chooser.
func (a *App) pathField(field, label, machine string, value *string) ui.Element {
	row := ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center))
	row.Children(func() {
		ui.Icon(jui.IconFolder).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(16))
		input := ui.TextInput(a.bindString(value)).ReadOnly(true).Label(label).Style(s.FontSize(textSize(textInterface, 0)), s.MinWidth(0), s.Grow(1))
		if path := strings.TrimSpace(*value); path != "" {
			input.Tooltip(path)
		}
		browseDisabled := a.hc == nil && pathPickerModeFor(field) == pathPickerModeDir
		jui.IconButton(jui.IconFolder, "browse "+label, "选择目录", browseDisabled, func() {
			a.openPathPicker(field, pathPickerOn(machine))
			a.publishUI()
		})
	})
	return row
}

// pathPickerView keeps locations and navigation on the same target machine.
func (a *App) pathPickerView() {
	if a.pathPickerIsSettingsField() {
		return
	}
	a.drawPathPicker()
}

// pathPickerInSettings draws the settings file chooser after the settings
// dialog, so it is the modal on top.
func (a *App) pathPickerInSettings() {
	if !a.pathPickerIsSettingsField() {
		return
	}
	a.drawPathPicker()
}

func (a *App) drawPathPicker() {
	p := &a.pathPicker
	summary := sel(a, func() string { return a.pathPickerSummary() })
	errText := sel(a, func() string {
		if a.pathPicker.fieldErr != "" {
			return a.pathPicker.fieldErr
		}
		return a.pathPicker.err
	})
	reason := sel(a, func() string { return a.pathPickerConfirmReason() })
	picked := sel(a, func() string { return a.pathPicker.picked })
	pathText := sel(a, func() string { return a.pathPicker.path })
	dirKey := sel(a, func() string {
		q := &a.pathPicker
		return fmt.Sprintf("%d|%s|%t|%s|%d|%d", q.seq, q.path, q.loading, q.err, len(q.entries), int(q.mode))
	})
	locKey := sel(a, func() string {
		q := &a.pathPicker
		return q.path + "\x00" + q.start + "\x00" + q.recentKey()
	})
	navKey := sel(a, func() string { return a.pathPicker.path })
	dialogPanel(a.bindBool(&p.open), "path picker dialog", 420, func(width, height float32) {
		p.chosen = ui.NewSignal("")
		dialogHeader(jui.IconFolder, "选择路径", summary.Peek(), "close path picker",
			a.closePathPicker)
		if width < 560 {
			ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Height(34), s.Width(s.Fill), s.NoShrink(true)).Children(func() {
				ui.Row().Style(s.Gap(jui.Space4)).Children(func() { a.pathPickerLocations(p, locKey) })
			})
			ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(jui.Space12)).Children(func() {
				a.pathPickerNavigation(p, navKey)
				a.pathPickerDirectory(p, dirKey)
			})
		} else {
			ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Gap(jui.Space20)).Children(func() {
				ui.ScrollView().Style(s.Width(150), s.NoShrink(true), s.Height(s.Fill), s.Padding(0, jui.Space16, 0, 0), s.BorderColor(s.Palette.
					Border), s.BorderWidth(0, 0.5, 0, 0)).Children(func() {
					ui.Column().Style(s.Gap(jui.Space4), s.Width(s.Fill)).Children(func() { a.pathPickerLocations(p, locKey) })
				})
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Gap(jui.Space12)).Children(func() {
					a.pathPickerNavigation(p, navKey)
					a.pathPickerDirectory(p, dirKey)
				})
			})
		}
		jui.DialogRule()
		ui.Dynamic(func() {
			if p.mode == pathPickerModeFile && picked.Get() != "" {
				ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Icon(jui.IconFile).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					ui.Text("已选择").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					ui.Text(picked).Style(s.FontSize(textSize(textCode, 0)), s.Font("monospace"), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Label("picker selected file").Tooltip(picked)
				})
			}
			inlineFieldError("path picker error", errText.Get())
			r := reason.Get()
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Icon(jui.IconFolder).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				ui.Text(pathText).Style(s.FontSize(textSize(textCode, 0)), s.Font("monospace"), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).
					Label("confirm path value").Tooltip(func() string { return summary.Get() + ":" + pathText.Get() })
				ui.Show(func() bool { return r != "" }, func() {
					ui.Text(r).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true)).
						Label("path picker reason").Tooltip(r)
				})
				jui.IconButton(jui.IconRefresh, "refresh path picker", "刷新", p.loading, func() {
					a.retryPathPicker()
					a.publishUI()
				})
				jui.IconButton(jui.IconCheck, "choose path", "选择 "+a.pathPickerSummary()+":"+a.pathPicker.pickedOrPath(),
					r != "", func() {
						a.confirmPathPicker()
						a.publishUI()
					})
			})
		})
	})
}

func (a *App) pathPickerLocations(p *pathPickerState, key *ui.Memo[string]) {
	ui.DynamicOn(key.Get, func(string) {
		start := p.start
		if start == "" {
			start = p.path
		}
		locations := []string{"/"}
		if filepath.IsAbs(start) && start != "/" {
			if parent := filepath.Dir(start); parent != "/" {
				locations = append(locations, parent)
			}
			locations = append(locations, start)
		}
		seen := make(map[string]bool, len(locations))
		for _, path := range locations {
			if seen[path] {
				continue
			}
			seen[path] = true
			a.pathPickerLocationRow(p, path, "location ")
		}
		recent := 0
		for _, entry := range p.recent {
			if entry.on != p.recentKey() || seen[entry.path] {
				continue
			}
			if recent == 0 {
				ui.Text("最近").Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space8, jui.Space4, jui.SpaceTight, jui.Space4)).Label("recent paths")
			}
			seen[entry.path] = true
			recent++
			a.pathPickerLocationRow(p, entry.path, "recent location ")
		}
	})
}

// pathPickerLocationRow is one shortcut in the picker's location rail.
func (a *App) pathPickerLocationRow(p *pathPickerState, path, label string) {
	b := ui.ButtonBase().Key(label+path).Style(s.Width(s.Fill), s.MinWidth(0), s.Justify(s.Start), s.Padding(jui.Space8), s.Gap(jui.Space8), s.Radius(jui.RadiusXS), s.Hover(s.Background(s.Palette.SurfaceHover))).Label(label + path).
		Tooltip(a.pathPickerSummary() + ":" + path).Children(func() {
		ui.Icon(jui.IconFolder).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		ui.Text(filepath.Base(path)).Style(s.FontSize(textSize(textInterface, 0)), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
	})
	if path == p.path {
		b.Style(s.Background(s.Palette.SurfaceHover))
	}
	b.OnClick(func() {
		if p.chosen != nil {
			p.chosen.Set("")
		}
		a.navigatePathPicker(path)
		a.publishUI()
	})
}

func (a *App) pathPickerNavigation(p *pathPickerState, key *ui.Memo[string]) {
	ui.DynamicOn(key.Get, func(path string) {
		ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Grow(1), s.MinWidth(0), s.Height(28)).Children(func() {
				ui.Row().Style(s.Gap(jui.SpaceTight), s.Align(s.Center)).Children(func() {
					parts := strings.Split(strings.Trim(path, "/"), "/")
					paths := []string{"/"}
					if path != "" && path != "/" {
						for i := range parts {
							paths = append(paths, "/"+strings.Join(parts[:i+1], "/"))
						}
					}
					for _, crumb := range paths {
						crumb := crumb
						b := ui.ButtonBase().Key(crumb).Style(s.Padding(jui.Space4, jui.Space4), s.Radius(jui.RadiusXS)).Label("breadcrumb " + crumb).Tooltip(crumb).Disabled(path == "").Children(func() {
							ui.Text(filepath.Base(crumb)).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
						})
						b.OnClick(func() {
							if p.chosen != nil {
								p.chosen.Set("")
							}
							a.navigatePathPicker(crumb)
							a.publishUI()
						})
					}
				})
			})
			jui.IconButton(jui.IconUp, "parent directory", "进入上级目录", !pickerCanGoUp(path), func() {
				if p.chosen != nil {
					p.chosen.Set("")
				}
				a.pathPickerUp()
				a.publishUI()
			})
		})
	})
}

func (a *App) pathPickerDirectory(p *pathPickerState, key *ui.Memo[string]) {
	ui.DynamicOn(key.Get, func(string) {
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Label("picker directory").Children(func() {
			switch {
			case p.loading:
				a.spinner("path-picker", s.Palette.TextMuted)
			case p.err != "":
				ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
					ui.Column().Style(s.Gap(jui.Space8), s.Width(s.Fill)).Children(func() {
						ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger)).Tooltip(p.err)
						ui.Text("目录不可读取").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.Width(s.Fill)).Label("path picker listing failed")
						jui.IconButton(jui.IconRefresh, "retry listing", "重试", false, func() {
							a.retryPathPicker()
							a.publishUI()
						})
					})
				})
			default:
				a.pathPickerList(p)
			}
		})
	})
}

func (a *App) pathPickerList(p *pathPickerState) {
	rows := a.pathPickerRows()
	p.builtRows = 0
	t := ui.Current().Theme()
	rowTheme := *t
	rowTheme.Accent = t.SurfacePressed
	rowTheme.AccentText = t.Text
	chosen := p.chosen
	if chosen == nil {
		chosen = ui.NewSignal("")
		p.chosen = chosen
	}
	p.list = ui.List(rows, func(row pathPickerRow) string { return row.path }, func(row pathPickerRow, lr ui.ListRow) {
		p.builtRows++
		ui.Themed(&rowTheme).Style(s.Width(s.Fill), s.Background(s.Transparent)).Children(func() {
			pathEntryRow(row.name, row.dir, row.enabled)
		})
	})
	p.list.Select(chosen).OnActivate(func(row pathPickerRow) {
		switch {
		case row.up:
			chosen.Set("")
			a.pathPickerUp()
		case row.dir:
			chosen.Set("")
			a.enterPathPickerDir(row.name)
		case p.mode == pathPickerModeFile:
			p.picked, p.fieldErr = row.path, ""
		}
		a.publishUI()
	}).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(jui.Space4))
	p.list.ScrollbarStyle(jui.MenuScrollbar)
	p.scrollTop = false
	ui.Watch(chosen.Get, func(path, prev string) {
		if path == "" && prev == "" {
			return
		}
		p.selected = -1
		for i, row := range rows {
			if row.path == path {
				p.selected = i
				break
			}
		}
		if p.mode == pathPickerModeFile {
			if i := p.selected; i >= 0 && i < len(rows) {
				if row := rows[i]; row.up || row.dir {
					if p.picked != "" {
						p.picked, p.fieldErr = "", ""
					}
				} else if p.picked != row.path {
					p.picked, p.fieldErr = row.path, ""
				}
			}
		}
		a.publishUI()
	})
}

// pathEntryRow draws one entry of the Files list or the path picker. The
// List chooses the row and reports the submit; the row only shows the
// entry, so a click selects it and a double click or Enter acts on it.
func pathEntryRow(name string, dir, enabled bool) {
	ic := jui.IconFile
	color := s.Palette.TextMuted
	dirColor := s.Palette.Accent
	if dir {
		ic = jui.IconFolder
		color = dirColor
	}
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Start), s.Padding(jui.Space4, jui.Space8), s.Gap(jui.Space8), s.When(!enabled, s.Opacity(0.45))).Label("path entry " + name).Children(func() {
		ui.Icon(ic).Style(s.FontSize(12), s.TextColor(color))
		ui.Text(name).Style(s.FontSize(textSize(textInterface, 0)), s.SingleLine(true))
	})
}
