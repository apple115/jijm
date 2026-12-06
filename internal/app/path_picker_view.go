package app

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// pathPickerViewState holds the List widget state for pathPickerState.
type pathPickerViewState struct {
	list ui.ListState
}

// pathField draws a path the person may not type: a leading glyph, a
// read-only display whose tooltip carries the whole path, and the browse
// button that opens the chooser.
func (a *App) pathField(c *ui.Context, field, label, machine string, value *string) ui.Element {
	t := c.Theme()
	row := ui.Row(c).Gap(6).AlignItems(ui.Center)
	row.Children(func() {
		ui.Icon(c, jui.IconFolder).FontSize(12).TextColor(t.TextMuted).Width(16)
		input := ui.TextInput(c, value).Label(label).ReadOnly(true).FontSize(textSize(textInterface, 0)).MinWidth(0).Grow(1)
		if path := strings.TrimSpace(*value); path != "" {
			input.Tooltip(path)
		}
		browseDisabled := a.hc == nil && pathPickerModeFor(field) == pathPickerModeDir
		jui.IconButton(c, jui.IconFolder, "browse "+label, "选择目录", browseDisabled, func() {
			a.openPathPicker(field, pathPickerOn(machine))
		})
	})
	return row
}

// pathPickerView keeps locations and navigation on the same target machine.
func (a *App) pathPickerView(c *ui.Context) {
	if a.pathPickerIsSettingsField() {
		return
	}
	a.drawPathPicker(c)
}

// pathPickerInSettings draws the settings file chooser after the settings
// dialog, so it is the modal on top.
func (a *App) pathPickerInSettings(c *ui.Context) {
	if !a.pathPickerIsSettingsField() {
		return
	}
	a.drawPathPicker(c)
}

func (a *App) drawPathPicker(c *ui.Context) {
	dialogPanel(c, &a.pathPicker.open, "path picker dialog", 420, func(width, height float32) {
		t, p := c.Theme(), &a.pathPicker
		dialogHeader(c, jui.IconFolder, "选择路径", a.pathPickerSummary(), "close path picker",
			a.closePathPicker)
		if width < 560 {
			ui.ScrollHorizontal(c).Height(34).FillWidth().Shrink(0).Children(func() {
				ui.Row(c).Gap(4).Children(func() { a.pathPickerLocations(c) })
			})
			ui.Column(c).Grow(1).MinHeight(0).Gap(10).Children(func() {
				a.pathPickerNavigation(c)
				a.pathPickerDirectory(c)
			})
		} else {
			ui.Row(c).Grow(1).MinHeight(0).Gap(18).Children(func() {
				ui.Scroll(c).Width(150).Shrink(0).FillHeight().Padding(0, 14, 0, 0).
					BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).Children(func() {
					ui.Column(c).Gap(4).FillWidth().Children(func() { a.pathPickerLocations(c) })
				})
				ui.Column(c).Grow(1).MinWidth(0).FillHeight().Gap(10).Children(func() {
					a.pathPickerNavigation(c)
					a.pathPickerDirectory(c)
				})
			})
		}
		jui.DialogRule(c)
		if p.mode == pathPickerModeFile && p.picked != "" {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, jui.IconFile).FontSize(12).TextColor(t.TextMuted)
				ui.Text(c, "已选择").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, p.picked).FontSize(textSize(textCode, 0)).Font("monospace").TextColor(t.Text).
					SingleLine().MinWidth(0).Grow(1).Label("picker selected file").Tooltip(p.picked)
			})
		}
		errText := p.fieldErr
		if errText == "" {
			errText = p.err
		}
		inlineFieldError(c, "path picker error", errText)
		reason := a.pathPickerConfirmReason()
		refreshDisabled := p.loading ||
			(p.mode != pathPickerModeFile && p.hostID == "" && a.hc == nil)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, jui.IconFolder).FontSize(12).TextColor(t.TextMuted)
			ui.Text(c, p.path).FontSize(textSize(textCode, 0)).Font("monospace").SingleLine().MinWidth(0).Grow(1).
				Label("confirm path value").Tooltip(a.pathPickerSummary() + ":" + p.path)
			if reason != "" {
				ui.Text(c, reason).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().Shrink(0).
					Label("path picker reason").Tooltip(reason)
			}
			jui.IconButton(c, jui.IconRefresh, "refresh path picker", "刷新", refreshDisabled, a.retryPathPicker)
			jui.IconButton(c, jui.IconCheck, "choose path", "选择 "+a.pathPickerSummary()+":"+p.pickedOrPath(),
				reason != "", a.confirmPathPicker)
		})
	})
}

func (a *App) pathPickerLocations(c *ui.Context) {
	p := &a.pathPicker
	// Use only paths already known on this machine, never the local process's home.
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
		a.pathPickerLocationRow(c, path, "location ")
	}
	recent := 0
	for _, entry := range p.recent {
		if entry.on != p.recentKey() || seen[entry.path] {
			continue
		}
		if recent == 0 {
			ui.Text(c, "最近").FontSize(textSize(textInterface, -1)).FontWeight(600).TextColor(c.Theme().TextMuted).
				Padding(8, 4, 2, 4).Label("recent paths")
		}
		seen[entry.path] = true
		recent++
		a.pathPickerLocationRow(c, entry.path, "recent location ")
	}
}

// pathPickerLocationRow is one shortcut in the picker's location rail.
func (a *App) pathPickerLocationRow(c *ui.Context, path, label string) {
	p := &a.pathPicker
	b := ui.ButtonBase(c.Key(label + path)).FillWidth().MinWidth(0).Justify(ui.Start).
		Padding(8).Gap(8).Radius(5).Label(label + path).
		Tooltip(a.pathPickerSummary() + ":" + path).Children(func() {
		ui.Icon(c, jui.IconFolder).FontSize(12).TextColor(c.Theme().TextMuted)
		ui.Text(c, filepath.Base(path)).FontSize(textSize(textInterface, 0)).SingleLine().MinWidth(0).Grow(1)
	})
	if path == p.path || b.Hovered() {
		b.Background(c.Theme().SurfaceHover)
	}
	if b.Clicked() {
		a.navigatePathPicker(path)
	}
}

func (a *App) pathPickerNavigation(c *ui.Context) {
	p := &a.pathPicker
	ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.ScrollHorizontal(c).Grow(1).MinWidth(0).Height(28).Children(func() {
			ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
				parts := strings.Split(strings.Trim(p.path, "/"), "/")
				paths := []string{"/"}
				if p.path != "" && p.path != "/" {
					for i := range parts {
						paths = append(paths, "/"+strings.Join(parts[:i+1], "/"))
					}
				}
				for _, path := range paths {
					b := ui.ButtonBase(c.Key(path)).Padding(4, 5).Radius(4).
						Label("breadcrumb " + path).Tooltip(path).Disabled(p.path == "").Children(func() {
						ui.Text(c, filepath.Base(path)).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted).SingleLine()
					})
					if b.Clicked() {
						a.navigatePathPicker(path)
					}
				}
			})
		})
		jui.IconButton(c, jui.IconUp, "parent directory", "进入上级目录", !pickerCanGoUp(p.path), a.pathPickerUp)
	})
}

func (a *App) pathPickerDirectory(c *ui.Context) {
	t, p := c.Theme(), &a.pathPicker
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Label("picker directory").Children(func() {
		switch {
		case p.loading:
			a.spinner(c, "path-picker", t.TextMuted)
		case p.err != "":
			ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c).Gap(8).FillWidth().Children(func() {
					ui.Icon(c, jui.IconAlert).FontSize(12).TextColor(t.Danger).Tooltip(p.err)
					ui.Text(c, "目录不可读取").FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
						FillWidth().Label("path picker listing failed")
					jui.IconButton(c, jui.IconRefresh, "retry listing", "重试", false, a.retryPathPicker)
				})
			})
		default:
			rows := a.pathPickerRows()
			p.list.Key = func(i int) any { return rows[i].path }
			if p.list.Selected == nil {
				p.selected = -1
				p.list.Selected = &p.selected
			}
			if p.scrollTop {
				p.list.ScrollTo(0, ui.Start)
				p.scrollTop = false
			}
			p.builtRows = 0
			rowTheme := *t
			rowTheme.Accent = t.TextMuted
			ui.Themed(c, jui.SidebarAppearance(t)).Grow(1).MinHeight(0).FillWidth().Background(t.Background).Children(func() {
				list := ui.List(c, &p.list, len(rows), func(i int) {
					p.builtRows++
					row := rows[i]
					selected := p.mode == pathPickerModeFile && i == p.selected && !row.dir && !row.up
					ui.Themed(c, &rowTheme).FillWidth().Background(ui.Transparent).Children(func() {
						pathEntryRow(c, row.name, row.dir, row.enabled, selected)
					})
				}).Grow(1).MinHeight(0).FillWidth().Gap(5)
				if p.mode == pathPickerModeFile {
					// The List owns the choice; a selected file is what the
					// footer confirms. A directory row clears it, because the
					// next listing shows another place.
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
				if list.Submitted() {
					if i := p.selected; i >= 0 && i < len(rows) {
						switch row := rows[i]; {
						case row.up:
							a.pathPickerUp()
						case row.dir:
							a.enterPathPickerDir(row.name)
						case p.mode == pathPickerModeFile:
							p.picked = row.path
							p.fieldErr = ""
						}
					}
				}
			})
		}
	})
}

// pathEntryRow draws one entry of the Files list or the path picker. The
// List chooses the row and reports the submit; the row only shows the
// entry, so a click selects it and a double click or Enter acts on it.
func pathEntryRow(c *ui.Context, name string, dir, enabled, selected bool) {
	t := c.Theme()
	ic := jui.IconFile
	color := t.TextMuted
	if dir {
		ic = jui.IconFolder
		color = t.Accent
	}
	row := ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.Start).
		Padding(3, 6).Gap(8).Label("path entry " + name).Children(func() {
		ui.Icon(c, ic).FontSize(12).TextColor(color)
		text := ui.Text(c, name).FontSize(textSize(textInterface, 0)).SingleLine()
		if selected {
			text.TextColor(t.Accent)
		}
	})
	if !enabled {
		row.Opacity(0.45)
	}
}
