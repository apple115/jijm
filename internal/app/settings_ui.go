package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// findHCPath is hc.FindPath with a test seam: autodetect and reset use it.
var findHCPath = hc.FindPath

var (
	settingsModelOptions = []string{"default", "haiku", "sonnet", "opus", "custom"}
	settingsThemeOptions = []string{"system", "light", "dark"}
)

// settingsFormState is the modal's editing state, owned by the UI thread.
// cfg holds the values that are actually applied and saved; the form only
// holds what the person is choosing.
type settingsFormState struct {
	modelChoice   string
	modelCustom   string
	theme         string
	notifications bool
	picker        filePickerState
}

// filePickerState is the local executable chooser. Every path is chosen
// with the pointer; the field it writes is read-only.
type filePickerState struct {
	open     bool
	dir      string
	entries  []pathEntry
	selected string
	err      string
}

// applyTheme installs the saved light or dark theme. With no choice the
// frame keeps mygo's system theme.
func (a *App) applyTheme(c *ui.Context) {
	switch a.cfg.Theme {
	case "light":
		c.SetTheme(ui.LightTheme())
	case "dark":
		c.SetTheme(ui.DarkTheme())
	}
}

// openSettings shows the modal with the form filled from the live config.
func (a *App) openSettings() {
	a.settingsOpen = true
	f := &a.settingsForm
	f.modelChoice, f.modelCustom = modelSelection(a.cfg.Model)
	f.theme = a.cfg.themePreference()
	f.notifications = a.cfg.notificationsEnabled()
	f.picker = filePickerState{}
}

// modelSelection turns a stored model id into the Select's choice and
// the custom field. An unknown id is "custom".
func modelSelection(model string) (choice, custom string) {
	switch model {
	case "":
		return "default", ""
	case "haiku", "sonnet", "opus":
		return model, ""
	default:
		return "custom", model
	}
}

// modelFromForm is the id to save: empty means the CLI's own default.
func modelFromForm(choice, custom string) string {
	switch choice {
	case "default":
		return ""
	case "haiku", "sonnet", "opus":
		return choice
	case "custom":
		return strings.TrimSpace(custom)
	}
	return ""
}

// applySettingsModel saves a model choice and replaces idle sidecars so
// the next turn uses it. A running turn keeps its model until turn_end.
func (a *App) applySettingsModel() {
	model := modelFromForm(a.settingsForm.modelChoice, a.settingsForm.modelCustom)
	if model == a.cfg.Model {
		return
	}
	a.cfg.Model = model
	queueSettings(func(s *settingsState) { s.Model = model })
	a.syncAllChatModels()
}

// applySettingsTheme saves the theme choice; the next frame paints it.
func (a *App) applySettingsTheme() {
	theme := a.settingsForm.theme
	if theme == "system" {
		theme = ""
	}
	if theme == a.cfg.Theme {
		return
	}
	a.cfg.Theme = theme
	queueSettings(func(s *settingsState) { s.Theme = theme })
}

// applySettingsNotifications saves the switch. The value is a pointer so
// that off is written and a missing field keeps meaning on.
func (a *App) applySettingsNotifications() {
	on := a.settingsForm.notifications
	if on == a.cfg.notificationsEnabled() {
		return
	}
	a.cfg.Notifications = &on
	queueSettings(func(s *settingsState) { s.Notifications = &on })
}

// settingsView is the settings modal. Every field is a control named for
// assistive technology; the hc path is read-only and only the chooser (or
// autodetect and reset) writes it.
func (a *App) settingsView(c *ui.Context) {
	ui.Modal(c, &a.settingsOpen, func() {
		t := c.Theme()
		f := &a.settingsForm

		ui.Icon(c, iconGear).FontSize(18).TextColor(t.Accent).Label("settings")

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconBot).FontSize(12).TextColor(t.TextMuted).Tooltip("model")
			if ui.Select(c, &f.modelChoice, settingsModelOptions).Label("model").Changed() {
				a.applySettingsModel()
			}
		})
		if f.modelChoice == "custom" {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconHash).FontSize(12).TextColor(t.TextMuted).Tooltip("model id")
				if ui.TextInput(c, &f.modelCustom).Label("model id").
					Placeholder("model id").Grow(1).Changed() {
					a.applySettingsModel()
				}
			})
		}

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconMonitor).FontSize(12).TextColor(t.TextMuted).Tooltip("theme")
			if ui.Select(c, &f.theme, settingsThemeOptions).Label("theme").Changed() {
				a.applySettingsTheme()
			}
		})

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconBell).FontSize(12).TextColor(t.TextMuted).Tooltip("notifications")
			if ui.Switch(c, &f.notifications).Label("notifications").Changed() {
				a.applySettingsNotifications()
			}
		})

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconServer).FontSize(12).TextColor(t.TextMuted).Tooltip("hc path")
			input := ui.TextInput(c, &a.cfg.HCPath).Label("hc path").
				Placeholder("自动检测").ReadOnly(true).Grow(1)
			if path := strings.TrimSpace(a.cfg.HCPath); path != "" {
				input.Tooltip(path)
			}
			iconButton(c, iconFolder, "browse hc", "选择 hc 可执行文件",
				false, a.openHCFilePicker)
			iconButton(c, iconRefresh, "detect hc", "自动检测", false, a.detectHCPath)
			iconButton(c, iconTrash, "reset hc", "重置为自动检测", false, a.resetHCPath)
			if a.runCtx == nil {
				ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Warning).
					Tooltip("重启 jijm 后生效")
			}
		})

		ui.Row(c).Gap(4).Justify(ui.End).Children(func() {
			iconButton(c, iconEsc, "close settings", "关闭", false,
				func() { a.settingsOpen = false })
		})
	})
	a.filePickerView(c)
}

// openHCFilePicker starts in the current executable's directory, or the
// home directory when there is no usable value.
func (a *App) openHCFilePicker() {
	start := ""
	if path := strings.TrimSpace(a.cfg.HCPath); path != "" && filepath.IsAbs(path) {
		start = filepath.Dir(path)
	}
	if start == "" {
		if home, err := os.UserHomeDir(); err == nil {
			start = home
		}
	}
	if start == "" {
		start = string(filepath.Separator)
	}
	p := &a.settingsForm.picker
	p.open = true
	p.dir = start
	p.entries = nil
	p.selected = ""
	p.err = ""
	a.loadHCFilePicker()
}

// loadHCFilePicker lists the current directory through this process's
// filesystem: the hc executable is always local.
func (a *App) loadHCFilePicker() {
	p := &a.settingsForm.picker
	entries, err := readLocalDir(p.dir)
	if err != nil {
		p.err = fmt.Sprintf("读取目录失败：%v", err)
		p.entries = nil
		return
	}
	p.err = ""
	p.entries = entries
}

// readLocalDir reads one directory: directories can be entered, files are
// offered for selection. Directories sort first, then by name.
func readLocalDir(dir string) ([]pathEntry, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]pathEntry, 0, len(ents))
	for _, e := range ents {
		name := e.Name()
		isDir := e.IsDir()
		if !isDir && e.Type()&os.ModeSymlink != 0 {
			if info, statErr := os.Stat(filepath.Join(dir, name)); statErr == nil {
				isDir = info.IsDir()
			}
		}
		out = append(out, pathEntry{Name: name, Dir: isDir})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (a *App) filePickerEnter(name string) {
	p := &a.settingsForm.picker
	p.dir = filepath.Join(p.dir, name)
	p.selected = ""
	a.loadHCFilePicker()
}

func (a *App) filePickerUp() {
	p := &a.settingsForm.picker
	parent := filepath.Dir(p.dir)
	if parent == p.dir {
		return
	}
	p.dir = parent
	p.selected = ""
	a.loadHCFilePicker()
}

func (a *App) filePickerSelect(name string) {
	p := &a.settingsForm.picker
	p.selected = filepath.Join(p.dir, name)
}

// confirmHCFilePicker applies the chosen executable and closes only on
// success; an unusable choice keeps the chooser open for another try.
func (a *App) confirmHCFilePicker() {
	p := &a.settingsForm.picker
	if !p.open || p.selected == "" {
		return
	}
	if !a.applyHCPath(p.selected) {
		return
	}
	p.open = false
}

// validateHCPath requires a regular executable file. A directory or a
// non-executable file cannot be run as hc.
func validateHCPath(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("hc 路径不可用：%v", err)
	}
	if info.IsDir() {
		return errors.New("hc 路径是目录，需要可执行文件")
	}
	if info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("hc 路径不可执行：%s", path)
	}
	return nil
}

// applyHCPath saves a chosen executable and reconnects at once. It
// reports whether the path was accepted.
func (a *App) applyHCPath(path string) bool {
	path = filepath.Clean(path)
	if err := validateHCPath(path); err != nil {
		a.notify(err.Error(), true)
		return false
	}
	a.cfg.HCPath = path
	a.hcPath = path
	queueSettings(func(s *settingsState) { s.HCPath = path })
	a.reconnectHC()
	return true
}

// detectHCPath fills the field with the hc found in PATH.
func (a *App) detectHCPath() {
	path := findHCPath()
	if path == "" {
		a.notify("PATH 中未找到 hc", true)
		return
	}
	a.applyHCPath(path)
}

// resetHCPath goes back to autodetect, both on disk and now.
func (a *App) resetHCPath() {
	a.cfg.HCPath = ""
	a.hcPath = findHCPath()
	queueSettings(func(s *settingsState) { s.HCPath = "" })
	a.reconnectHC()
}

// reconnectHC rebuilds the hc client after a path change. Without a
// running context (before Start, or while stopping) the new path is
// saved for the next launch and the UI says so.
func (a *App) reconnectHC() {
	if a.runCtx == nil || a.stopping {
		a.notify("hc 路径已保存，重启 jijm 后生效", false)
		return
	}
	if a.hc != nil {
		a.hc.Close()
	}
	a.hc = nil
	a.conn = hc.ConnStatus{}
	a.machinesLoaded = false
	a.projectsLoaded = false
	a.startHCClient(a.runCtx)
	a.notify("hc 路径已更新，正在重连", false)
}

// filePickerView is the local executable chooser: directories open, a
// file is selected with one click, and the check writes it to hc_path.
func (a *App) filePickerView(c *ui.Context) {
	p := &a.settingsForm.picker
	ui.Modal(c, &p.open, func() {
		t := c.Theme()

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconFile).FontSize(18).TextColor(t.Accent).Label("hc file picker")
			ui.Text(c, p.dir).FontSize(12).Font("monospace").SingleLine().Grow(1)
		})
		if p.selected != "" {
			ui.Text(c, p.selected).FontSize(10).TextColor(t.TextMuted).
				Font("monospace").SingleLine()
		}

		switch {
		case p.err != "":
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Tooltip(p.err)
				ui.Text(c, p.err).FontSize(11).TextColor(t.Danger).SingleLine().Grow(1)
				iconButton(c, iconRefresh, "retry hc listing", "重试", false,
					a.loadHCFilePicker)
			})
		default:
			ui.Scroll(c).MaxHeight(260).FillWidth().Children(func() {
				ui.Column(c).Gap(1).FillWidth().AlignItems(ui.Start).Children(func() {
					a.filePickerRow(c, "..", true, false,
						filepath.Dir(p.dir) != p.dir, a.filePickerUp)
					for _, entry := range p.entries {
						entry := entry
						selected := !entry.Dir && p.selected == filepath.Join(p.dir, entry.Name)
						a.filePickerRow(c, entry.Name, entry.Dir, selected, true, func() {
							if entry.Dir {
								a.filePickerEnter(entry.Name)
								return
							}
							a.filePickerSelect(entry.Name)
						})
					}
				})
			})
		}

		ui.Row(c).Gap(4).Justify(ui.End).Children(func() {
			iconButton(c, iconUp, "up hc directory", "上一级",
				filepath.Dir(p.dir) == p.dir, a.filePickerUp)
			iconButton(c, iconRefresh, "refresh hc directory", "刷新", false,
				a.loadHCFilePicker)
			iconButton(c, iconCheck, "choose hc executable", "选择",
				p.selected == "" || p.err != "", a.confirmHCFilePicker)
			iconButton(c, iconEsc, "close hc file picker", "关闭", false,
				func() { p.open = false })
		})
	})
}

// filePickerRow is one entry. A selected file is painted with the accent
// so the check button's target is visible.
func (a *App) filePickerRow(c *ui.Context, name string, dir, selected, enabled bool, fn func()) {
	t := c.Theme()
	ic := iconFile
	color := t.TextMuted
	if dir {
		ic = iconFolder
		color = t.Accent
	}
	b := ui.ButtonBase(c).FillWidth().AlignItems(ui.Start).Justify(ui.Start).
		Padding(3, 6).Radius(6).Gap(8).
		Label("hc entry " + name).Disabled(!enabled).Children(func() {
		ui.Icon(c, ic).FontSize(12).TextColor(color)
		text := ui.Text(c, name).FontSize(12).SingleLine()
		if selected {
			text.TextColor(t.Accent)
		}
	})
	switch {
	case !enabled:
		b.Opacity(0.45)
	case selected:
		b.Background(t.SurfaceHover)
	case b.Hovered():
		b.Background(t.SurfaceHover)
	}
	if enabled && b.Clicked() {
		fn()
	}
}
