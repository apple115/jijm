package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
	githubpkg "jijm/internal/github"
	"jijm/internal/hc"
)

// findHCPath, findNodePath, findSidecarPath and findGitHubPath are the
// autodetect probes with test seams: detect and reset use them and never
// read a configured path.
var (
	findHCPath      = hc.FindPath
	findNodePath    = func() string { p, _ := claude.FindNode(""); return p }
	findSidecarPath = func() string { p, _ := claude.Find(); return p }
	findGitHubPath  = func() string { p, _ := githubpkg.FindGH(""); return p }
)

// The read-only path fields and their picker's target.
const (
	pathTargetHC          = "hc"
	pathTargetNode        = "node"
	pathTargetSidecar     = "sidecar"
	pathTargetGitHub      = "github"
	pathTargetGitHubRepos = "github-repos"
)

var (
	settingsModelOptions = []string{"default", "haiku", "sonnet", "opus", "custom"}
	settingsThemeOptions = []string{"system", "light", "dark"}
)

// settingsFormState is the modal's editing state, owned by the UI thread.
// cfg holds the values that are actually applied and saved; the form only
// holds what the person is choosing.
type settingsFormState struct {
	modelChoice string
	// modelCustom is the draft model id the field is editing. It becomes
	// the applied model only when the field is submitted or loses the
	// focus: a half-typed id must never restart the idle sidecars.
	modelCustom string
	// modelFocused is whether the custom field held the focus on the last
	// frame; the first frame without it is the blur that commits.
	modelFocused bool
	// modelErr is why the last custom id was refused. The modal stays open
	// and the applied model is untouched while it shows.
	modelErr      string
	theme         string
	notifications bool
	picker        filePickerState
	// mobilePort is the port field's draft; mobileErr is the last listen or
	// validation failure shown under the mobile section. mobilePortFocused
	// tells the frame the field lost the focus, which commits the draft
	// like every other field; openLastFrame lets the frame after a close
	// commit a draft the close button did not see.
	mobilePort         string
	mobileErr          string
	mobilePortFocused  bool
	mobileRelayURL     string
	mobileRelayErr     string
	mobileRelayFocused bool
	relayResetOpen     bool
	// mobileOffConfirm is the 移动端 switch's pending off confirmation. The
	// listener keeps running until the person accepts the warning.
	mobileOffConfirm bool
	// hosts is the 远端 host section's add/remove state.
	hosts         settingsHostsForm
	openLastFrame bool
}

// filePickerState is the local executable chooser. Every path is chosen
// with the pointer; the field it writes is read-only.
type filePickerState struct {
	// target is the settings field the chosen file writes: hc, node or
	// sidecar.
	target string
	open   bool
	// linked means the shared path picker is drawing this choice; the
	// fields below mirror its state for callers that still read the old
	// local chooser's state. An unlinked picker is the local fallback the
	// tests drive directly.
	linked   bool
	dir      string
	entries  []pathEntry
	selected string
	err      string
	// loading is a listing on its way; seq drops one that finishes after
	// the person moved elsewhere or closed the chooser.
	loading bool
	seq     uint64
	// list is the entries' place and choice, so a huge directory builds
	// only the rows in view.
	list        ui.ListState
	selectedRow int
	scrollTop   bool
	// builtRows counts the rows the List built in the last frame, so a
	// test can prove a huge directory is not built whole.
	builtRows int
}

// applyTheme installs the saved light or dark theme. With no choice the
// frame keeps mygo's system theme.
func (a *App) applyTheme(c *ui.Context) {
	dark := c.Theme().Dark
	switch a.cfg.Theme {
	case "light":
		dark = false
	case "dark":
		dark = true
	}
	theme := *lightAppearance
	if dark {
		theme = *darkAppearance
	}
	theme.Font = a.fontFamily(fontInterface)
	c.SetTheme(&theme)
}

// openSettings shows the modal with the form filled from the live config.
func (a *App) openSettings() {
	a.settingsOpen = true
	f := &a.settingsForm
	f.modelChoice, f.modelCustom = modelSelection(a.cfg.Model)
	f.modelFocused = false
	f.modelErr = ""
	f.theme = a.cfg.themePreference()
	f.notifications = a.cfg.notificationsEnabled()
	f.picker = filePickerState{}
	f.mobilePort = strconv.Itoa(a.mobile.Port)
	f.mobileErr = ""
	f.mobilePortFocused = false
	f.mobileRelayURL = a.mobile.Relay.URL
	f.mobileRelayErr = ""
	f.mobileRelayFocused = false
	f.relayResetOpen = false
	a.resetSettingsHostsForm()
	f.openLastFrame = true
	a.refreshNotificationStatus()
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

// validateModelID rejects a custom id the CLI cannot use: none at all, one
// with whitespace in it, or one carrying a control character.
func validateModelID(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("模型 id 不能为空")
	}
	for _, r := range id {
		switch {
		case unicode.IsControl(r):
			return errors.New("模型 id 不能包含控制字符")
		case unicode.IsSpace(r):
			return errors.New("模型 id 不能包含空格")
		}
	}
	return nil
}

// applySettingsModel saves a model choice and replaces idle sidecars so
// the next turn uses it. A running turn keeps its model until turn_end. A
// custom id is validated first: an unusable one is refused with the reason
// left for the view to show, and neither the applied model nor any sidecar
// changes.
func (a *App) applySettingsModel() bool {
	f := &a.settingsForm
	if f.modelChoice == "custom" {
		id := strings.TrimSpace(f.modelCustom)
		if err := validateModelID(id); err != nil {
			f.modelErr = err.Error()
			return false
		}
		f.modelCustom = id
	}
	f.modelErr = ""
	model := modelFromForm(f.modelChoice, f.modelCustom)
	if model == a.cfg.Model {
		return true
	}
	a.cfg.Model = model
	queueSettings(func(s *settingsState) { s.Model = model })
	a.syncAllChatModels()
	return true
}

// onModelChoiceChanged handles the model Select. A concrete option is an
// explicit commit. "custom" only reveals the id field: a custom id is
// committed by that field (Enter, blur or the check glyph), never by the
// mere choice, whose draft is empty and would otherwise clear the model
// and restart every idle sidecar with the CLI default.
func (a *App) onModelChoiceChanged() {
	f := &a.settingsForm
	f.modelFocused = false
	f.modelErr = ""
	if f.modelChoice != "custom" {
		a.applySettingsModel()
	}
}

// modelChoiceApplied reports whether the form holds the model that is in
// force, so the apply glyph can say so. An invalid custom draft is never
// "applied", even when it trims to the current id.
func (a *App) modelChoiceApplied() bool {
	f := &a.settingsForm
	if f.modelChoice == "custom" && validateModelID(f.modelCustom) != nil {
		return false
	}
	return modelFromForm(f.modelChoice, f.modelCustom) == a.cfg.Model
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
	a.notificationPreferenceChanged()
}

// closeSettings closes the modal after committing the port draft. An
// invalid draft keeps the form open with its reason instead of losing the
// change.
func (a *App) closeSettings() {
	if a.commitMobilePortDraft() && a.commitMobileRelayURLDraft() {
		a.settingsOpen = false
		return
	}
	err := a.settingsForm.mobileErr
	if err == "" {
		err = a.settingsForm.mobileRelayErr
	}
	a.notify(err, true)
}

// commitMobilePortDraft applies the port field when it differs from the
// live port. It reports whether nothing is left to apply.
func (a *App) commitMobilePortDraft() bool {
	f := &a.settingsForm
	if strings.TrimSpace(f.mobilePort) == strconv.Itoa(a.mobile.Port) {
		return true
	}
	a.applyMobilePort()
	return f.mobileErr == ""
}

// commitMobileRelayURLDraft applies the relay URL field on close or blur.
func (a *App) commitMobileRelayURLDraft() bool {
	f := &a.settingsForm
	if strings.TrimSpace(f.mobileRelayURL) == a.mobile.Relay.URL {
		return true
	}
	a.applyMobileRelayURL()
	return f.mobileRelayErr == ""
}

// settingsView groups choices, notification access and program locations.
func (a *App) settingsView(c *ui.Context) {
	f := &a.settingsForm
	a.syncSettingsPickerMirror()
	// A close the header did not see (the backdrop, Escape) still commits
	// the port: the draft is a setting like every other field, never
	// silently discarded.
	if f.openLastFrame && !a.settingsOpen && !(a.commitMobilePortDraft() && a.commitMobileRelayURLDraft()) {
		err := f.mobileErr
		if err == "" {
			err = f.mobileRelayErr
		}
		a.notify(err, true)
	}
	f.openLastFrame = a.settingsOpen
	managementDialog(c, &a.settingsOpen, "settings dialog", func(width, height float32, panel ui.Element) {
		dialogHeader(c, iconGear, "设置", "", "close settings", a.closeSettings)
		ui.Scroll(c).FillWidth().MaxHeight(height - 48).MinHeight(0).Label("settings content").Children(func() {
			// Keep the rightmost buttons clear of the overlay scrollbar's
			// press area once the sections overflow a short window.
			ui.Column(c).FillWidth().Padding(0, 12, 0, 0).Gap(16).Children(func() {
				ui.Column(c).FillWidth().Children(func() {
					settingsSectionTitle(c, "模型与外观")
					a.settingsChoices(c)
				})
				dialogRule(c)
				ui.Column(c).FillWidth().Children(func() {
					settingsSectionTitle(c, "字体")
					a.settingsFonts(c, height)
				})
				dialogRule(c)
				ui.Column(c).FillWidth().Children(func() {
					settingsSectionTitle(c, "通知")
					a.settingsNotifications(c)
				})
				ui.Column(c).FillWidth().Children(func() {
					settingsSectionTitle(c, "程序位置")
					ui.Column(c).FillWidth().Gap(0).Label("program paths").Children(func() {
						ui.Text(c, "路径只通过文件选择器修改").
							FontSize(12).TextColor(c.Theme().TextMuted).Padding(0, 0, 4, 0)
						a.settingsPathRow(c, iconServer, "hc", pathTargetHC, "hc path", "选择 hc 可执行文件",
							&a.cfg.HCPath, a.detectHCPath, a.resetHCPath,
							a.runCtx == nil)
						dialogRule(c)
						a.settingsPathRow(c, iconTerminal, "node", pathTargetNode, "node path", "选择 Node 可执行文件",
							&a.cfg.NodePath,
							func() { a.detectPath(pathTargetNode) },
							func() { a.resetPath(pathTargetNode) }, true)
						dialogRule(c)
						a.settingsPathRow(c, iconFile, "sidecar", pathTargetSidecar, "sidecar path", "选择 sidecar/main.mjs",
							&a.cfg.SidecarPath,
							func() { a.detectPath(pathTargetSidecar) },
							func() { a.resetPath(pathTargetSidecar) }, true)
						ui.Text(c, "路径会即时保存；Node 与 sidecar 的改动在重启 jijm 后生效").
							FontSize(12).TextColor(c.Theme().TextMuted).Padding(6, 0)
					})
				})
				dialogRule(c)
				ui.Column(c).FillWidth().Children(func() {
					settingsSectionTitle(c, "GitHub")
					ui.Column(c).FillWidth().Gap(0).Label("github paths").Children(func() {
						ui.Text(c, "GitHub 标签页只读；gh 留空时自动检测").
							FontSize(12).TextColor(c.Theme().TextMuted).Padding(0, 0, 4, 0)
						a.settingsPathRow(c, iconGithub, "gh", pathTargetGitHub, "gh path", "选择 gh 可执行文件",
							&a.cfg.GitHubPath,
							func() { a.detectPath(pathTargetGitHub) },
							func() { a.resetPath(pathTargetGitHub) }, false)
						dialogRule(c)
						a.settingsPathRow(c, iconRepo, "repos", pathTargetGitHubRepos, "github repos path", "选择仓库文件夹",
							&a.cfg.GitHubReposDir,
							func() { a.detectPath(pathTargetGitHubRepos) },
							func() { a.resetPath(pathTargetGitHubRepos) }, false)
						ui.Text(c, "仓库文件夹中的一级子目录会被扫描；默认 ~/Develop").
							FontSize(12).TextColor(c.Theme().TextMuted).Padding(6, 0)
					})
				})
				dialogRule(c)
				dialogRule(c)
				ui.Column(c).FillWidth().Children(func() {
					settingsSectionTitle(c, "移动端")
					a.settingsMobile(c)
				})
				dialogRule(c)
				ui.Column(c).FillWidth().Children(func() {
					settingsSectionTitle(c, "远端 host")
					a.settingsRemoteHosts(c)
				})
				dialogRule(c)
				ui.Column(c).FillWidth().Children(func() {
					settingsSectionTitle(c, "关于")
					version := a.runningVersion()
					ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).
						Label("settings version " + version).Children(func() {
						ui.Icon(c, iconHelp).FontSize(13).TextColor(c.Theme().TextMuted).Width(18).Shrink(0)
						ui.Text(c, "版本").FontSize(12).SingleLine().Shrink(0)
						ui.Text(c, version).FontSize(12).TextColor(c.Theme().TextMuted).
							SingleLine().MinWidth(0).Grow(1)
					})
				})
			})
		})
	})
	a.addRemoteHostView(c)
	a.filePickerView(c)
	// The settings dialog is drawn after the window's global picker call,
	// so its file chooser is drawn here to stay on top.
	a.pathPickerInSettings(c)
}

// settingsMobile draws the mobile listener switch, status, port and the
// entry to the pairing modal (spec 8.4).
func (a *App) settingsMobile(c *ui.Context) {
	t, f := c.Theme(), &a.settingsForm
	locked := len(a.mobile.Devices) > 0
	ui.Column(c).FillWidth().Gap(8).Label("mobile settings").Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconPhone).FontSize(14).TextColor(t.TextMuted).Width(18).Shrink(0).Tooltip("移动端")
			enabled := a.mobile.Enabled
			if ui.Switch(c, &enabled).Label("mobile access").Tooltip("允许手机通过局域网或 Tailscale 连接").Changed() {
				a.changeHostRole(enabled)
			}
			label, color, glyph := a.mobileStatusText(t)
			ui.Row(c).Gap(6).MinWidth(0).Grow(1).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, glyph).FontSize(12).TextColor(color).Shrink(0)
				ui.Text(c, label).FontSize(12).TextColor(color).SingleLine().
					MinWidth(0).Grow(1).Label("mobile status " + label)
			})
			pairTip := "配对设备…"
			if !a.mobileListening() {
				// The button stays usable: the modal still shows paired
				// devices and explains that the listener must be enabled.
				pairTip = "移动端未监听：打开可查看设备，启用移动端后才能新建设备"
			}
			iconButton(c, iconKey, "pair devices", pairTip, false, a.openMobilePairing)
		})
		if f.mobileOffConfirm {
			ui.Column(c).FillWidth().Gap(8).Padding(10).Radius(8).
				Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Children(func() {
				ui.Text(c, "关闭本机 host？").FontSize(13).Bold().FillWidth()
				ui.Text(c, hostRoleOffWarning).FontSize(12).TextColor(t.TextMuted).FillWidth()
				destructiveFooter(c, "cancel disable host", "关闭 host", "confirm disable host",
					"关闭本机 host 角色", "", false, a.cancelHostRoleOff, a.confirmHostRoleOff)
			})
		}
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconServer).FontSize(13).TextColor(t.TextMuted).Width(18).Shrink(0).Tooltip("监听端口")
			ui.Text(c, "端口").FontSize(12).SingleLine().Shrink(0)
			in := ui.TextInput(c, &f.mobilePort).Label("mobile port").FontSize(12).
				BorderWidth(0.5).MinWidth(0).Grow(1).Height(26)
			if locked {
				in.Disabled(true).Tooltip("先移除全部配对设备，再修改端口")
			}
			switch {
			case in.Submitted():
				a.applyMobilePort()
			case f.mobilePortFocused && !in.Focused():
				// Leaving the field commits it, like every other setting.
				a.commitMobilePortDraft()
			}
			f.mobilePortFocused = in.Focused() && !locked
			iconButton(c, iconCheck, "apply mobile port", "应用端口",
				locked, a.applyMobilePort)
		})
		if locked {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconLock).FontSize(11).TextColor(t.TextMuted).Width(18).Shrink(0)
				ui.Text(c, "已配对设备时端口锁定；移除全部设备后可修改").
					FontSize(12).TextColor(t.TextMuted).MinWidth(0).Grow(1)
			})
		}
		ui.Text(c, "手机用系统相机扫码；需同一局域网或 Tailscale；jijm 退出后断开").
			FontSize(12).TextColor(t.TextMuted)
		if f.mobileErr != "" {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Width(18).Shrink(0)
				ui.Text(c, f.mobileErr).FontSize(12).TextColor(t.Danger).
					SingleLine().MinWidth(0).Grow(1).Tooltip(f.mobileErr)
			})
		}

		dialogRule(c)
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconCloud).FontSize(14).TextColor(t.TextMuted).Width(18).Shrink(0).Tooltip("Cloudflare 中转")
			ui.Text(c, "Cloudflare 中转").FontSize(12).TextColor(t.TextMuted).Shrink(0)
			enabled := a.mobile.Relay.Enabled
			if ui.Switch(c, &enabled).Label("relay enabled").
				Tooltip("Cloudflare 中转：手机离开局域网和 Tailscale 时仍可连接").Changed() {
				f.mobileRelayErr = ""
				if err := a.setMobileRelayEnabled(enabled); err != nil {
					f.mobileRelayErr = err.Error()
				}
				f.mobileRelayURL = a.mobile.Relay.URL
			}
			label, color, glyph := a.mobileRelayStatusText(t)
			ui.Row(c).Gap(6).MinWidth(0).Grow(1).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, glyph).FontSize(12).TextColor(color).Shrink(0)
				status := ui.Text(c, label).FontSize(12).TextColor(color).SingleLine().
					MinWidth(0).Grow(1).Label("relay status " + label)
				if msg := a.mobileRelayError(); msg != "" {
					status.Tooltip(msg)
				}
			})
		})
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconGlobe).FontSize(13).TextColor(t.TextMuted).Width(18).Shrink(0).Tooltip("中转地址")
			in := ui.TextInput(c, &f.mobileRelayURL).Label("relay url").FontSize(12).
				Placeholder("https://<name>.workers.dev").BorderWidth(0.5).
				MinWidth(0).Grow(1).Height(26)
			if in.Changed() {
				f.mobileRelayErr = ""
			}
			switch {
			case in.Submitted():
				a.applyMobileRelayURL()
			case f.mobileRelayFocused && !in.Focused():
				a.commitMobileRelayURLDraft()
			}
			f.mobileRelayFocused = in.Focused()
			iconButton(c, iconCheck, "apply relay url", "应用中转地址", false, a.applyMobileRelayURL)
		})
		if room := a.mobile.Relay.Room; room != "" {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconKey).FontSize(13).TextColor(t.TextMuted).Width(18).Shrink(0).Tooltip("房间")
				ui.Text(c, "房间").FontSize(12).SingleLine().Shrink(0)
				ui.TextInputBase(c, &room).Label("relay room").ReadOnly(true).FontSize(11).
					Font("monospace").TextColor(t.TextMuted).BorderWidth(0.5).
					MinWidth(0).Grow(1).Height(26)
				iconButton(c, iconClipboard, "copy relay room", "复制房间号", false, func() {
					c.WriteClipboard(room)
					c.Toast("已复制房间号")
				})
				iconButton(c, iconRefresh, "regenerate relay room", "重新生成房间", false, func() {
					f.relayResetOpen = true
				})
			})
			if f.relayResetOpen {
				ui.Column(c).FillWidth().Gap(8).Padding(10).Radius(8).
					Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Children(func() {
					ui.Text(c, "重新生成房间？").FontSize(13).Bold().FillWidth()
					destructiveFooter(c, "cancel regenerate room", "重新生成", "confirm regenerate relay room",
						"旧配对链接与已配对手机将无法再通过中转连接",
						"房间与主机密钥都会轮换；直连配对不受影响", false,
						func() { f.relayResetOpen = false },
						func() {
							f.relayResetOpen = false
							if err := a.regenerateMobileRelayRoom(); err != nil {
								f.mobileRelayErr = err.Error()
							}
						})
				})
			}
		}
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconMonitor).FontSize(13).TextColor(t.TextMuted).Width(18).Shrink(0).
				Tooltip("中转时允许电脑画面")
			ui.Text(c, "中转时允许电脑画面").FontSize(12).SingleLine().Shrink(0)
			allow := a.mobile.Relay.AllowComputer
			if ui.Switch(c, &allow).Label("allow computer over relay").
				Tooltip("每帧消耗一次中转额度，默认关闭").Changed() {
				f.mobileRelayErr = ""
				if err := a.setMobileRelayAllowComputer(allow); err != nil {
					f.mobileRelayErr = err.Error()
				}
			}
		})
		if f.mobileRelayErr != "" {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Width(18).Shrink(0)
				ui.Text(c, f.mobileRelayErr).FontSize(12).TextColor(t.Danger).
					SingleLine().MinWidth(0).Grow(1).Tooltip(f.mobileRelayErr)
			})
		}
	})
}

// mobileRelayStatusText is the relay row's one-line state. A relay that was
// enabled but has no live client (the mobile listener is off) reads 未启用,
// which is what the person can act on.
func (a *App) mobileRelayStatusText(t *ui.Theme) (string, ui.Color, *ui.SVG) {
	if !a.mobile.Relay.Enabled {
		return "未启用", t.TextMuted, iconDot
	}
	if a.mobileRelay == nil {
		if a.mobileRelayErr != "" {
			return "连接失败", t.Danger, iconAlert
		}
		return "未启用", t.TextMuted, iconDot
	}
	if a.mobileRelay.Connected() {
		return "已连接", t.Success, iconDot
	}
	if a.mobileRelay.LastError() != "" || a.mobileRelayErr != "" {
		return "连接失败", t.Danger, iconAlert
	}
	return "连接中", t.Warning, iconDot
}

// mobileRelayError is the tooltip behind a failed relay row.
func (a *App) mobileRelayError() string {
	if a.mobileRelayErr != "" {
		return a.mobileRelayErr
	}
	if a.mobileRelay != nil {
		return a.mobileRelay.LastError()
	}
	return ""
}

// mobileStatusText is the settings row's one-line state: off, listening on
// the first LAN address, or how many phones are connected.
func (a *App) mobileStatusText(t *ui.Theme) (string, ui.Color, *ui.SVG) {
	if !a.mobileListening() {
		if a.mobile.Enabled {
			return "未监听", t.Warning, iconAlert
		}
		return "未启用", t.TextMuted, iconDot
	}
	if n := a.mobileConnectedCount(); n > 0 {
		return fmt.Sprintf("已连接 %d 台", n), t.Success, iconDot
	}
	host := "127.0.0.1"
	if len(a.mobileHostAddrs) > 1 {
		host = a.mobileHostAddrs[0]
	}
	return fmt.Sprintf("监听中 · %s:%d", host, a.mobile.Port), t.Success, iconDot
}

// applyMobilePort parses the port field and applies it. The error stays in
// the form so the settings row can explain a refusal. A draft equal to the
// live port is already applied and does not restart the listener.
func (a *App) applyMobilePort() {
	f := &a.settingsForm
	if strings.TrimSpace(f.mobilePort) == strconv.Itoa(a.mobile.Port) {
		f.mobileErr = ""
		return
	}
	port, err := strconv.Atoi(strings.TrimSpace(f.mobilePort))
	if err != nil {
		f.mobileErr = "端口必须是数字"
		return
	}
	if err := a.setMobilePort(port); err != nil {
		f.mobileErr = err.Error()
		return
	}
	f.mobileErr = ""
	f.mobilePort = strconv.Itoa(a.mobile.Port)
}

// applyMobileRelayURL parses the relay URL field and saves it. An invalid
// draft stays in the form so the row can explain the refusal.
func (a *App) applyMobileRelayURL() {
	f := &a.settingsForm
	if strings.TrimSpace(f.mobileRelayURL) == a.mobile.Relay.URL {
		f.mobileRelayErr = ""
		return
	}
	if err := a.setMobileRelayURL(f.mobileRelayURL); err != nil {
		f.mobileRelayErr = err.Error()
		return
	}
	f.mobileRelayErr = ""
	f.mobileRelayURL = a.mobile.Relay.URL
}

// mobilePairingView is the pairing modal: QR, URI with copy, device name,
// paired device list and reset with a second confirmation (spec 8.4).
func (a *App) mobilePairingView(c *ui.Context, width, height float32) {
	p := &a.mobilePairing
	managementDialog(c, &p.open, "mobile pairing dialog", func(panelWidth, panelHeight float32, panel ui.Element) {
		dialogHeader(c, iconPhone, "配对设备", "", "close pairing", func() { p.open = false })
		ui.Scroll(c).FillWidth().MaxHeight(panelHeight - 48).MinHeight(0).Label("pairing content").Children(func() {
			ui.Column(c).FillWidth().Gap(12).Children(func() {
				size := min(float32(220), max(float32(160), min(width, panelWidth)-90))
				if p.qr != nil {
					ui.Row(c).FillWidth().Children(func() {
						ui.Spacer(c)
						ui.Image(c, p.qr).Width(size).Height(size).Fit(ui.Contain).Radius(4).
							Label("pairing QR code")
						ui.Spacer(c)
					})
				} else {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Icon(c, iconPhone).FontSize(36).TextColor(c.Theme().TextMuted)
						ui.Text(c, "新建设备后显示二维码").FontSize(12).TextColor(c.Theme().TextMuted)
					})
				}

				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.TextInputBase(c, &p.uri).Label("pairing link").ReadOnly(true).
						FontSize(11).Font("monospace").TextColor(c.Theme().TextMuted).
						MinWidth(0).Grow(1).Height(26).Placeholder("先启用移动端连接")
					iconButton(c, iconClipboard, "copy pairing link", "复制配对链接", p.uri == "", func() {
						c.WriteClipboard(p.uri)
						c.Toast("已复制配对链接")
					})
				})

				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconPhone).FontSize(13).TextColor(c.Theme().TextMuted).Width(18).Shrink(0)
					in := ui.TextInput(c, &p.deviceName).Label("device name").FontSize(12).
						Placeholder("设备名称").BorderWidth(0.5).MinWidth(0).Grow(1).Height(26)
					if in.Submitted() {
						_ = a.newMobileDevice()
					}
					actionButton(c, actionPrimary, "新建设备", "new device",
						"创建配对链接与二维码", !a.mobileListening(), func() {
							_ = a.newMobileDevice()
						})
				})

				if p.err != "" {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, iconAlert).FontSize(12).TextColor(c.Theme().Danger).Width(18).Shrink(0)
						ui.Text(c, p.err).FontSize(12).TextColor(c.Theme().Danger).
							SingleLine().MinWidth(0).Grow(1).Tooltip(p.err)
					})
				}

				if len(a.mobile.Devices) > 0 {
					dialogRule(c)
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						for _, device := range a.mobile.Devices {
							d := device
							ui.Row(c).Key("mobile device " + d.ID).FillWidth().Gap(8).
								AlignItems(ui.Center).Children(func() {
								ui.Icon(c, iconPhone).FontSize(12).
									TextColor(c.Theme().TextMuted).Width(18).Shrink(0)
								ui.Text(c, d.Name).FontSize(12).SingleLine().MinWidth(0).Grow(1)
								ui.Text(c, mobileLastSeenLabel(d.LastSeen)).FontSize(12).
									TextColor(c.Theme().TextMuted).Shrink(0)
								iconButton(c, iconTrash, "remove device "+d.Name,
									"移除 "+d.Name, false, func() { _ = a.removeMobileDevice(d.ID) })
							})
						}
					})
				}

				ui.Text(c, "手机用系统相机扫码；需同一局域网或 Tailscale；jijm 退出后断开").
					FontSize(12).TextColor(c.Theme().TextMuted).SingleLine().
					MinWidth(0).Grow(1).Tooltip("配对链接包含密钥，不要发送给他人")
				if p.resetOpen && len(a.mobile.Devices) > 0 {
					ui.Column(c).FillWidth().Gap(8).Padding(10).Radius(8).
						Background(c.Theme().Surface).BorderWidth(0.5).
						BorderColor(c.Theme().Border).Children(func() {
						ui.Text(c, fmt.Sprintf("移除全部 %d 台设备？", len(a.mobile.Devices))).
							FontSize(13).Bold().FillWidth()
						destructiveFooter(c, "cancel reset pairing", "重置", "confirm reset pairing",
							"移除全部配对设备，旧连接立即断开",
							"旧连接会立即断开，需要重新扫码配对", false,
							func() { p.resetOpen = false }, a.resetMobilePairing)
					})
				} else {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						ui.Spacer(c)
						b := ui.Button(c, "重置配对").FontSize(12).Padding(4, 9).Radius(6).
							Label("reset pairing").Disabled(len(a.mobile.Devices) == 0).
							Tooltip("移除全部配对设备，旧连接立即断开")
						if b.Clicked() {
							p.resetOpen = true
						}
					})
				}
			})
		})
	})
}

// settingsSectionTitle is the quiet heading above one group of settings.
func settingsSectionTitle(c *ui.Context, text string) {
	t := c.Theme()
	ui.Text(c, text).FontSize(12).FontWeight(600).TextColor(t.TextMuted).Padding(0, 0, 8, 0)
}

func (a *App) settingsChoices(c *ui.Context) {
	t, f := c.Theme(), &a.settingsForm
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconBot).FontSize(14).TextColor(t.TextMuted).Width(18).Shrink(0).Tooltip("模型")
			ui.Text(c, "模型").FontSize(12).TextColor(t.TextMuted).Width(32).Shrink(0)
			label := settingsModelLabel(f.modelChoice)
			if ui.Select(c, &label, settingsModelLabels).Label("model").Tooltip("模型").
				FontSize(12).BorderWidth(0.5).MinWidth(0).Grow(1).Changed() {
				f.modelChoice = settingsModelValue(label)
				a.onModelChoiceChanged()
			}
		})
		if f.modelChoice == "custom" {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconHash).FontSize(13).TextColor(t.TextMuted).Width(18).Shrink(0).Tooltip("model id")
				in := ui.TextInput(c, &f.modelCustom).Label("model id").FontSize(12).BorderWidth(0.5).MinWidth(0).Grow(1)
				// Typing only edits the draft. Enter, blur and the check commit it.
				if in.Changed() {
					f.modelErr = ""
				}
				switch {
				case in.Submitted():
					a.applySettingsModel()
				case f.modelFocused && !in.Focused():
					a.applySettingsModel()
				}
				f.modelFocused = in.Focused()
				iconButton(c, iconCheck, "apply model", "应用模型", a.modelChoiceApplied(),
					func() { a.applySettingsModel() })
			})
			if f.modelErr != "" {
				ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconAlert).FontSize(12).Width(18).Shrink(0).TextColor(t.Danger).Tooltip(f.modelErr)
					ui.Text(c, f.modelErr).FontSize(12).TextColor(t.Danger).
						SingleLine().MinWidth(0).Grow(1).Tooltip(f.modelErr)
				})
			}
		}
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconMonitor).FontSize(14).TextColor(t.TextMuted).Width(18).Shrink(0).Tooltip("外观")
			ui.Text(c, "外观").FontSize(12).TextColor(t.TextMuted).Width(32).Shrink(0)
			label := settingsThemeLabel(f.theme)
			if ui.Select(c, &label, settingsThemeLabels).Label("theme").Tooltip("外观").
				FontSize(12).BorderWidth(0.5).MinWidth(0).Grow(1).Changed() {
				f.theme = settingsThemeValue(label)
				a.applySettingsTheme()
			}
		})
	})
}

var (
	// The default option names what it defers to, so "默认" is not mistaken
	// for a jijm-chosen model.
	settingsModelLabels = []string{"默认（CLI 默认模型）", "Haiku", "Sonnet", "Opus", "自定义"}
	settingsThemeLabels = []string{"跟随系统", "浅色", "深色"}
)

func settingsModelLabel(value string) string {
	switch value {
	case "default":
		return settingsModelLabels[0]
	case "custom":
		return settingsModelLabels[4]
	case "haiku":
		return settingsModelLabels[1]
	case "sonnet":
		return settingsModelLabels[2]
	case "opus":
		return settingsModelLabels[3]
	}
	return value
}

func settingsModelValue(label string) string {
	switch label {
	case settingsModelLabels[0]:
		return "default"
	case settingsModelLabels[4]:
		return "custom"
	case settingsModelLabels[1]:
		return "haiku"
	case settingsModelLabels[2]:
		return "sonnet"
	case settingsModelLabels[3]:
		return "opus"
	}
	return label
}

func settingsThemeLabel(value string) string {
	switch value {
	case "system":
		return settingsThemeLabels[0]
	case "light":
		return settingsThemeLabels[1]
	case "dark":
		return settingsThemeLabels[2]
	}
	return value
}

func settingsThemeValue(label string) string {
	switch label {
	case settingsThemeLabels[0]:
		return "system"
	case settingsThemeLabels[1]:
		return "light"
	case settingsThemeLabels[2]:
		return "dark"
	}
	return label
}

// settingsActionInk is the glyph ink of a settings row action. TextMuted
// alone is too faint for a lone 13px stroke on the dialog surface, so idle
// icons sit closer to body text and hover reaches it outright.
func settingsActionInk(t *ui.Theme, hovered bool) ui.Color {
	if hovered {
		return t.Text
	}
	return t.TextMuted.Mix(t.Text, 0.55)
}

// settingsIconButton is the settings rows' high-contrast glyph action, so
// reset and detect stay legible without turning the row into a button bar.
func settingsIconButton(c *ui.Context, ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(5).Radius(6).Label(label).Tooltip(tip).Disabled(disabled)
	ink := settingsActionInk(t, b.Hovered())
	b.Children(func() {
		ui.Icon(c, ic).FontSize(13).TextColor(ink)
	})
	if disabled {
		b.Opacity(0.35)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		fn()
	}
	return b
}

// validatePathTarget checks one settings file before it is written. The
// path picker uses it to keep a refused choice in place with a reason
// instead of a toast that outlives the row.
func validatePathTarget(target, path string) error {
	switch target {
	case pathTargetSidecar:
		return validateSidecarPath(path)
	case pathTargetNode:
		return validateExecutablePath("Node", path)
	case pathTargetGitHub:
		return validateExecutablePath("gh", path)
	case pathTargetGitHubRepos:
		return validateGitHubReposPath(path)
	default:
		return validateHCPath(path)
	}
}

// validateGitHubReposPath requires a directory: the panel scans its
// immediate children for .git.
func validateGitHubReposPath(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("GitHub 仓库文件夹不可用：%v", err)
	}
	if !info.IsDir() {
		return errors.New("GitHub 仓库路径不是文件夹")
	}
	return nil
}

// openSettingsFilePicker opens the one path picker in file mode for a
// settings target. The old local chooser's state is mirrored so callers
// that inspect it see the same open, target and directory.
func (a *App) openSettingsFilePicker(target string) {
	a.openPathPicker(pathPickerField(target), "")
	m := &a.settingsForm.picker
	m.target = target
	m.open = true
	m.linked = true
	m.dir = a.pathPicker.path
	m.selected = a.pathPicker.picked
	m.err = ""
	m.selectedRow = -1
	m.list = ui.ListState{}
	m.scrollTop = true
}

// syncSettingsPickerMirror keeps the linked local chooser state in step
// with the shared picker, including a close from Escape or the backdrop.
func (a *App) syncSettingsPickerMirror() {
	m := &a.settingsForm.picker
	if !m.linked {
		return
	}
	if !a.settingsOpen || !a.pathPicker.open {
		m.open = false
		m.linked = false
		m.selected = ""
		m.err = ""
		return
	}
	m.open = true
	m.dir = a.pathPicker.path
	m.selected = a.pathPicker.picked
	m.err = a.pathPicker.fieldErr
}

// clearSettingsPickerMirror closes the old chooser state after the shared
// picker applied a settings file.
func (a *App) clearSettingsPickerMirror() {
	m := &a.settingsForm.picker
	if !m.linked {
		return
	}
	m.open = false
	m.linked = false
	m.selected = ""
	m.err = ""
}

// Paths remain read-only and copyable, with the program and its actions
// above the value so long locations have the same room on every row.
func (a *App) settingsPathRow(c *ui.Context, ic *ui.SVG, name, target, fieldLabel, browseTip string, value *string, detect, reset func(), restart bool) {
	t := c.Theme()
	configured := strings.TrimSpace(*value) != ""
	// The path shares the project form's row: name, one read-only field,
	// then its actions. Keeping the value in the field is what makes the
	// two screens read as the same control. A clipped value keeps its
	// whole path in a tooltip.
	ui.Row(c).FillWidth().Height(34).Gap(8).AlignItems(ui.Center).Label(name + " path row").Children(func() {
		ui.Icon(c, ic).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0).Tooltip(fieldLabel)
		ui.Text(c, pathName(name)).FontSize(12).SingleLine().Width(50).Shrink(0)
		if restart {
			ui.Icon(c, iconAlert).FontSize(11).TextColor(t.TextMuted).
				Label(name + " restart required").Tooltip("修改路径后需重启 jijm 生效")
		}
		placeholder := "自动检测"
		if target == pathTargetGitHubRepos {
			placeholder = "默认 ~/Develop"
		}
		field := ui.TextInputBase(c, value).Label(fieldLabel).ReadOnly(true).Placeholder(placeholder).
			FontSize(12).Font("monospace").TextColor(t.TextMuted).
			MinWidth(0).Grow(1).Height(26)
		if path := strings.TrimSpace(*value); path != "" {
			field.Tooltip(path)
		}
		settingsIconButton(c, iconFolder, "browse "+name, browseTip, false, func() {
			a.openSettingsFilePicker(target)
		})
		settingsIconButton(c, iconRefresh, "detect "+name, "自动检测 "+pathName(name), false, detect)
		settingsIconButton(c, iconTrash, "reset "+name, "重置 "+pathName(name)+" 为自动检测", !configured, reset)
	})
}

// openHCFilePicker opens the local chooser for the hc executable.
func (a *App) openHCFilePicker() {
	a.openFilePicker(pathTargetHC)
}

// openFilePicker starts in the current value's directory, or the home
// directory when there is no usable value.
func (a *App) openFilePicker(target string) {
	start := ""
	if path := strings.TrimSpace(a.pathValue(target)); path != "" && filepath.IsAbs(path) {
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
	p.target = target
	p.open = true
	p.linked = false
	p.dir = start
	p.entries = nil
	p.selected = ""
	p.err = ""
	p.selectedRow = -1
	p.scrollTop = true
	if p.list.Selected == nil {
		p.list.Selected = &p.selectedRow
	}
	a.requestFilePickerListing()
}

// requestFilePickerListing lists the current directory off the UI thread:
// a large or slow directory must not freeze the frame. The result lands on
// the UI thread, unless the person moved elsewhere first.
func (a *App) requestFilePickerListing() {
	p := &a.settingsForm.picker
	p.seq++
	seq, dir := p.seq, p.dir
	p.loading = true
	p.err = ""
	go func() {
		entries, err := readLocalDir(dir)
		a.submit(func() { a.applyFilePickerListing(seq, entries, err) })
	}()
}

// applyFilePickerListing installs one listing unless the chooser closed or
// moved on since it was asked for.
func (a *App) applyFilePickerListing(seq uint64, entries []pathEntry, err error) {
	p := &a.settingsForm.picker
	if !p.open || p.seq != seq {
		return
	}
	p.loading = false
	if err != nil {
		p.entries = nil
		p.err = fmt.Sprintf("读取目录失败：%v", err)
		return
	}
	p.err = ""
	p.entries = entries
}

// loadFilePicker lists the current directory on this thread and installs
// it at once. The views never call it: they go through
// requestFilePickerListing. It stays the seam tests use to fill the
// chooser without a frame.
func (a *App) loadFilePicker() {
	p := &a.settingsForm.picker
	p.seq++
	entries, err := readLocalDir(p.dir)
	a.applyFilePickerListing(p.seq, entries, err)
}

// loadHCFilePicker is the hc-named alias older tests use.
func (a *App) loadHCFilePicker() { a.loadFilePicker() }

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
	p.selectedRow = -1
	p.scrollTop = true
	a.requestFilePickerListing()
}

func (a *App) filePickerUp() {
	p := &a.settingsForm.picker
	parent := filepath.Dir(p.dir)
	if parent == p.dir {
		return
	}
	p.dir = parent
	p.selected = ""
	p.selectedRow = -1
	p.scrollTop = true
	a.requestFilePickerListing()
}

func (a *App) filePickerSelect(name string) {
	p := &a.settingsForm.picker
	p.selected = filepath.Join(p.dir, name)
}

// confirmFilePicker applies the chosen file to the picker's target and
// closes only on success; an unusable choice keeps the chooser open for
// another try.
func (a *App) confirmFilePicker() {
	p := &a.settingsForm.picker
	if !p.open || p.selected == "" {
		return
	}
	if !a.applyPath(p.target, p.selected) {
		return
	}
	p.open = false
}

// confirmHCFilePicker is the hc-named alias older tests use.
func (a *App) confirmHCFilePicker() { a.confirmFilePicker() }

// pathValue is the configured value of one target, or "" for autodetect.
func (a *App) pathValue(target string) string {
	switch target {
	case pathTargetNode:
		return a.cfg.NodePath
	case pathTargetSidecar:
		return a.cfg.SidecarPath
	case pathTargetGitHub:
		return a.cfg.GitHubPath
	case pathTargetGitHubRepos:
		return a.cfg.GitHubReposDir
	default:
		return a.cfg.HCPath
	}
}

// setPathValue writes one target's configured value.
func (a *App) setPathValue(target, path string) {
	switch target {
	case pathTargetNode:
		a.cfg.NodePath = path
	case pathTargetSidecar:
		a.cfg.SidecarPath = path
	case pathTargetGitHub:
		a.cfg.GitHubPath = path
	case pathTargetGitHubRepos:
		a.cfg.GitHubReposDir = path
	default:
		a.cfg.HCPath = path
	}
}

// pathName is the target's name in messages.
func pathName(target string) string {
	switch target {
	case pathTargetNode:
		return "Node"
	case pathTargetSidecar:
		return "sidecar"
	case pathTargetGitHub:
		return "gh"
	case pathTargetGitHubRepos:
		return "GitHub 仓库文件夹"
	case "gh":
		return "gh"
	case "repos":
		return "仓库"
	default:
		return "hc"
	}
}

// autodetectPath probes for one target without reading a configured path.
func autodetectPath(target string) string {
	switch target {
	case pathTargetNode:
		return findNodePath()
	case pathTargetSidecar:
		return findSidecarPath()
	case pathTargetGitHub:
		return findGitHubPath()
	case pathTargetGitHubRepos:
		return defaultGitHubReposDir()
	default:
		return findHCPath()
	}
}

// defaultGitHubReposDir is the folder the panel scans when nothing is
// configured: ~/Develop.
func defaultGitHubReposDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, "Develop")
}

// validateExecutablePath requires a regular executable file. A directory or
// a non-executable file cannot be run.
func validateExecutablePath(name, path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s 路径不可用：%v", name, err)
	}
	if info.IsDir() {
		return fmt.Errorf("%s 路径是目录，需要可执行文件", name)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("%s 路径不可执行：%s", name, path)
	}
	return nil
}

// validateSidecarPath requires a regular file: main.mjs is run by Node, so
// it does not need an executable bit.
func validateSidecarPath(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("sidecar 路径不可用：%v", err)
	}
	if info.IsDir() {
		return errors.New("sidecar 路径是目录，需要 main.mjs 文件")
	}
	return nil
}

// validateHCPath requires a regular executable file. A directory or a
// non-executable file cannot be run as hc.
func validateHCPath(path string) error {
	return validateExecutablePath("hc", path)
}

// applyHCPath saves a chosen hc executable and reconnects at once. It
// reports whether the path was accepted.
func (a *App) applyHCPath(path string) bool {
	return a.applyPath(pathTargetHC, path)
}

// applyPath saves one chosen path. hc reconnects at once; Node and the
// sidecar already have running child processes, so those say a restart is
// needed instead of pretending they can be swapped live.
func (a *App) applyPath(target, path string) bool {
	path = filepath.Clean(path)
	switch target {
	case pathTargetSidecar:
		if err := validateSidecarPath(path); err != nil {
			a.notify(err.Error(), true)
			return false
		}
		a.cfg.SidecarPath = path
		queueSettings(func(s *settingsState) { s.SidecarPath = path })
		a.notify("sidecar 路径已保存，重启 jijm 后生效", false)
		return true
	case pathTargetNode:
		if err := validateExecutablePath("Node", path); err != nil {
			a.notify(err.Error(), true)
			return false
		}
		a.cfg.NodePath = path
		queueSettings(func(s *settingsState) { s.NodePath = path })
		a.notify("Node 路径已保存，重启 jijm 后生效", false)
		return true
	case pathTargetGitHub:
		if err := validateExecutablePath("gh", path); err != nil {
			a.notify(err.Error(), true)
			return false
		}
		a.cfg.GitHubPath = path
		a.github.ghErr = ""
		a.github.cache = nil
		queueSettings(func(s *settingsState) { s.GitHubPath = path })
		if a.inspector.tab == inspectorGitHub {
			a.loadGitHub(true)
		}
		return true
	case pathTargetGitHubRepos:
		if err := validateGitHubReposPath(path); err != nil {
			a.notify(err.Error(), true)
			return false
		}
		a.cfg.GitHubReposDir = path
		a.github.reposLoaded = false
		a.github.selected = githubpkg.Repo{}
		a.github.data = githubData{}
		queueSettings(func(s *settingsState) { s.GitHubReposDir = path })
		if a.inspector.tab == inspectorGitHub {
			a.loadGitHubRepos()
		}
		return true
	default:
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
}

// detectHCPath fills the field with the hc found by autodetect.
func (a *App) detectHCPath() { a.detectPath(pathTargetHC) }

// detectPath fills one field with the path autodetect finds. It never reads
// the configured path, so it can recover from a wrong value.
func (a *App) detectPath(target string) {
	path := autodetectPath(target)
	if path == "" {
		a.notify(fmt.Sprintf("未找到 %s：已搜索 JIJM_%s、PATH 与常见安装目录；请在设置里指定 %s 路径",
			pathName(target), strings.ToUpper(pathName(target)), pathName(target)), true)
		return
	}
	a.applyPath(target, path)
}

// resetHCPath goes back to autodetect, both on disk and now.
func (a *App) resetHCPath() { a.resetPath(pathTargetHC) }

// resetPath clears one configured path, including what is on disk.
func (a *App) resetPath(target string) {
	a.setPathValue(target, "")
	switch target {
	case pathTargetNode:
		queueSettings(func(s *settingsState) { s.NodePath = "" })
		a.notify("Node 路径已重置为自动检测，重启 jijm 后生效", false)
	case pathTargetSidecar:
		queueSettings(func(s *settingsState) { s.SidecarPath = "" })
		a.notify("sidecar 路径已重置为自动检测，重启 jijm 后生效", false)
	case pathTargetGitHub:
		queueSettings(func(s *settingsState) { s.GitHubPath = "" })
		a.github.ghErr = ""
		a.github.cache = nil
		a.notify("gh 路径已重置为自动检测", false)
		if a.inspector.tab == inspectorGitHub {
			a.loadGitHub(true)
		}
	case pathTargetGitHubRepos:
		queueSettings(func(s *settingsState) { s.GitHubReposDir = "" })
		a.github.reposLoaded = false
		a.github.selected = githubpkg.Repo{}
		a.github.data = githubData{}
		a.notify("GitHub 仓库文件夹已重置为 ~/Develop", false)
		if a.inspector.tab == inspectorGitHub {
			a.loadGitHubRepos()
		}
	default:
		a.hcPath = findHCPath()
		queueSettings(func(s *settingsState) { s.HCPath = "" })
		a.reconnectHC()
	}
}

// reconnectHC rebuilds the hc client after a path change. Without a
// running context (before Start, or while stopping) the new path is
// saved for the next launch and the UI says so.
//
// Only the quick state changes run on the UI thread. A shell start in
// flight can take its whole deadline to answer, and ending its terminal
// can take more, so those waits run on a goroutine; the client swap is
// then submitted back to the UI thread. hcReconnecting keeps the panels
// from attaching a shell or terminal to the client being closed.
func (a *App) reconnectHC() {
	if a.runCtx == nil || a.stopping {
		a.notify("hc 路径已保存，重启 jijm 后生效", false)
		return
	}
	if a.hcReconnecting {
		// The switch in flight starts the new client from the current
		// a.hcPath, so it already carries this change.
		a.notify("hc 路径已更新，正在重连", false)
		return
	}
	a.hcReconnecting = true

	// The Terminal and Shell streams are attached to the old daemon. End
	// them before Close: the new server never created their addresses, so
	// its Kill/Rm would leak them and its label lookup could never adopt
	// them. (This is not an app quit: quit leaves terminals for the same
	// daemon to adopt.) A pending start is cancelled here and its goroutine
	// ends its own terminal once hc answers. Parked scopes belong to the
	// old daemon too, so every address is collected.
	a.stopTerminal()
	address := a.clearShell()
	parked := a.takeParkedShells()
	starts := append([]*shellStart(nil), a.shell.starts...)
	addresses := a.takeShellStarts()
	if address != "" {
		addresses = append(addresses, address)
	}
	addresses = append(addresses, parked...)

	old, oldRPC, ctx := a.hc, a.shellClient(), a.runCtx
	a.notify("hc 路径已更新，正在重连", false)
	go func() {
		// A Run gets its full deadline; wait for it plus the cleanup
		// budget so its terminal can still be ended through the old
		// client.
		a.waitShellStarts(starts, shellStartTimeout+shellStopTimeout)
		for _, pending := range addresses {
			a.shellKillRmThrough(oldRPC, pending)
		}
		a.waitShellCleanup(shellStopTimeout)
		a.submit(func() { a.finishHCReconnect(old, oldRPC, ctx) })
	}()
}

// finishHCReconnect claims the starts that answered while the old
// terminals were ending; their addresses still belong to the old client.
// The claim runs here because a start's reply lands on the UI thread.
func (a *App) finishHCReconnect(old *hc.Client, oldRPC shellRPC, ctx context.Context) {
	if a.stopping || a.runCtx != ctx {
		a.hcReconnecting = false
		return
	}
	pending := a.takeShellStarts()
	if len(pending) == 0 {
		a.installHCReconnect(old, ctx)
		return
	}
	go func() {
		for _, address := range pending {
			a.shellKillRmThrough(oldRPC, address)
		}
		a.submit(func() { a.installHCReconnect(old, ctx) })
	}()
}

// installHCReconnect closes the old client and starts the new one. It
// runs on the UI thread: the old client is closed before the new one
// exists, and its handlers check a.hc, so no callback from the old
// daemon can overwrite the new state.
func (a *App) installHCReconnect(old *hc.Client, ctx context.Context) {
	if a.stopping || a.runCtx != ctx {
		a.hcReconnecting = false
		return
	}
	if a.hc != nil && a.hc != old {
		// Someone else installed a client; leave it and this reconnect's
		// guard behind.
		a.hcReconnecting = false
		return
	}
	if a.hc != nil {
		a.hc.Close()
	}
	a.hc = nil
	a.conn = hc.ConnStatus{}
	a.machinesLoaded = false
	// The new hc is a different document server: its chats and projects
	// documents have their own version and merge base, so none of the old
	// server's state may be reused for a write.
	a.resetChatDocuments()
	a.resetProjectDocuments()
	// The new daemon has its own terminals. Until its snapshot replaces
	// a.state, the old projection must not feed shell adoption.
	a.shell.stateStale = true
	a.startHCClient(ctx)
	a.hcReconnecting = false
}

// pickerName labels the chooser's target: hc, node or sidecar.
func (a *App) pickerName() string {
	switch a.settingsForm.picker.target {
	case pathTargetNode:
		return "node"
	case pathTargetSidecar:
		return "sidecar"
	default:
		return "hc"
	}
}

// filePickerView is the local file chooser: directories open, a file is
// selected with one click, and the check writes it to the target's path.
func (a *App) filePickerView(c *ui.Context) {
	p := &a.settingsForm.picker
	// The shared picker draws every settings browse now; this local chooser
	// remains the fallback the direct openFilePicker calls and tests drive.
	if p.linked {
		return
	}
	name := a.pickerName()
	ui.Modal(c, &p.open, func() {
		t := c.Theme()

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconFile).FontSize(18).TextColor(t.Accent).Label(name + " file picker")
			ui.Text(c, p.dir).FontSize(12).Font("monospace").SingleLine().Grow(1)
		})
		if p.selected != "" {
			ui.Text(c, p.selected).FontSize(12).TextColor(t.TextMuted).
				Font("monospace").SingleLine()
		}

		switch {
		case p.loading:
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				a.spinner(c, "file-picker", t.TextMuted)
			})
		case p.err != "":
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Tooltip(p.err)
				ui.Text(c, p.err).FontSize(12).TextColor(t.Danger).SingleLine().Grow(1)
				iconButton(c, iconRefresh, "retry "+name+" listing", "重试", false,
					a.requestFilePickerListing)
			})
		default:
			rows := a.filePickerRows()
			p.list.Key = func(i int) any { return rows[i].path }
			if p.list.Selected == nil {
				p.selectedRow = -1
				p.list.Selected = &p.selectedRow
			}
			if p.scrollTop {
				p.list.ScrollTo(0, ui.Start)
				p.scrollTop = false
			}
			p.builtRows = 0
			list := ui.List(c, &p.list, len(rows), func(i int) {
				p.builtRows++
				row := rows[i]
				a.filePickerRow(c, row.name, row.dir,
					!row.up && !row.dir && p.selected == row.path, row.enabled)
			}).MaxHeight(260).FillWidth()
			// A click chooses a row; only a file is the check button's
			// target. Directories are entered by Enter or a double click.
			if i := p.selectedRow; i >= 0 && i < len(rows) {
				if row := rows[i]; row.dir {
					p.selected = ""
				} else {
					p.selected = row.path
				}
			}
			if list.Submitted() {
				if i := p.selectedRow; i >= 0 && i < len(rows) {
					switch row := rows[i]; {
					case row.up:
						a.filePickerUp()
					case row.dir:
						a.filePickerEnter(row.name)
					default:
						a.filePickerSelect(row.name)
					}
				}
			}
		}

		ui.Row(c).Gap(4).Justify(ui.End).Children(func() {
			iconButton(c, iconUp, "up "+name+" directory", "上一级",
				filepath.Dir(p.dir) == p.dir || p.loading, a.filePickerUp)
			iconButton(c, iconRefresh, "refresh "+name+" directory", "刷新",
				p.loading, a.requestFilePickerListing)
			iconButton(c, iconCheck, "choose "+name+" file", "选择",
				p.loading || p.selected == "" || p.err != "", a.confirmFilePicker)
			iconButton(c, iconEsc, "close "+name+" file picker", "关闭", false,
				func() { p.open = false })
		})
	})
}

// filePickerRow is one entry of the chooser's List. The List chooses the
// row and reports the submit; the row only shows the entry.
func (a *App) filePickerRow(c *ui.Context, name string, dir, selected, enabled bool) {
	t := c.Theme()
	ic := iconFile
	color := t.TextMuted
	if dir {
		ic = iconFolder
		color = t.Accent
	}
	b := ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.Start).
		Padding(3, 6).Gap(8).
		Label(a.pickerName() + " entry " + name).Children(func() {
		ui.Icon(c, ic).FontSize(12).TextColor(color)
		text := ui.Text(c, name).FontSize(12).SingleLine()
		if selected {
			text.TextColor(t.Accent)
		}
	})
	if !enabled {
		b.Opacity(0.45)
	}
}

// filePickerEntry is one row of the chooser. path is what the row stands
// for, the child's absolute path or the parent's for "..", which the List
// keys its rows by.
type filePickerEntry struct {
	name    string
	dir     bool
	up      bool
	enabled bool
	path    string
}

// filePickerRows is ".." followed by the listing. The root keeps its ".."
// row, muted, as it always showed it. The rows are plain data; the List
// builds only those in view.
func (a *App) filePickerRows() []filePickerEntry {
	p := &a.settingsForm.picker
	parent := filepath.Dir(p.dir)
	up := parent != p.dir
	rows := make([]filePickerEntry, 0, len(p.entries)+1)
	rows = append(rows, filePickerEntry{
		name:    "..",
		dir:     true,
		up:      true,
		enabled: up,
		path:    parent,
	})
	for _, entry := range p.entries {
		rows = append(rows, filePickerEntry{
			name:    entry.Name,
			dir:     entry.Dir,
			enabled: true,
			path:    filepath.Join(p.dir, entry.Name),
		})
	}
	return rows
}
