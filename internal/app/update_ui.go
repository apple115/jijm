package app

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

const (
	updateCheckTimeout   = 20 * time.Second
	updateInstallTimeout = 30 * time.Minute
)

type updateRelease struct {
	version string
	install func(ctx context.Context, progress func(downloaded, total int64)) error
}

var (
	fetchUpdateRelease = defaultFetchUpdateRelease
	openUpdateWindow   = updater.CheckForUpdates
	relaunchApp        = mygo.App.Relaunch
	watchUpdateFeed    = updater.OnChange
	feedUpdateVersion  = updater.AvailableVersion
)

func defaultFetchUpdateRelease(ctx context.Context) (*updateRelease, error) {
	update, err := mygo.Updater.Check(ctx)
	if err != nil {
		return nil, err
	}
	if update == nil {
		return nil, nil
	}
	return &updateRelease{version: update.Version, install: update.Install}, nil
}

type updateCheckState struct {
	checking       bool
	failed         bool
	upToDate       bool
	available      string
	err            string
	release        *updateRelease
	installing     bool
	progress       int
	installed      bool
	installFailed  string
	toastKey       string
	toastDismissed string
	toastActed     bool
}

const updateToastID = "app-update"

func (a *App) updateAvailable() bool {
	st := &a.updateCheck
	return st.available != "" || st.installing || st.installed || st.installFailed != ""
}

func (a *App) syncUpdateToast() {
	c := ui.Current()
	st := &a.updateCheck
	var key string
	var toast ui.Toast
	switch {
	case st.installed:
		key = "installed|" + st.available
		toast = ui.Toast{
			ID:          updateToastID,
			Title:       i18n.Tf("Update %s ready", "新版本 %s 已就绪", st.available),
			Description: i18n.T("Click to relaunch and apply", "点击立即重启并应用更新"),
			Timeout:     -1,
			Action:      i18n.T("Relaunch", "立即重启"),
			OnAction: func() {
				st.toastActed = true
				relaunchApp()
			},
		}
	case st.installing:
		key = fmt.Sprintf("installing|%s|%d", st.available, st.progress)
		toast = ui.Toast{
			ID:          updateToastID,
			Title:       i18n.Tf("Downloading update %s (%d%%)", "正在下载更新 %s (%d%%)", st.available, st.progress),
			Description: i18n.T("You will be prompted to relaunch when ready", "下载完成后将提示重启"),
			Timeout:     -1,
		}
	case st.installFailed != "":
		key = "failed|" + st.available + "|" + st.installFailed
		toast = ui.Toast{
			ID:          updateToastID,
			Title:       i18n.T("Update failed", "更新失败"),
			Description: st.installFailed,
			Type:        "error",
			Timeout:     -1,
			Action:      i18n.T("Retry", "重试"),
			OnAction: func() {
				st.toastActed = true
				a.installUpdate(st)
				a.publishUI()
			},
		}
	case st.available != "" && st.toastDismissed != st.available:
		ver := st.available
		key = "available|" + ver
		toast = ui.Toast{
			ID:          updateToastID,
			Title:       i18n.Tf("New version %s available", "发现新版本 %s", ver),
			Description: i18n.Tf("Current version %s", "当前版本 %s", a.runningVersion()),
			Timeout:     -1,
			Action:      i18n.T("Update", "立即更新"),
			OnAction: func() {
				st.toastActed = true
				if st.release != nil {
					a.startInstall(st, st.release)
				} else {
					a.installUpdate(st)
				}
				a.publishUI()
			},
			OnClose: func() {
				if st.toastActed {
					st.toastActed = false
					return
				}
				st.toastDismissed = ver
			},
		}
	}
	if key == st.toastKey {
		return
	}
	prev := st.toastKey
	st.toastKey = key
	if key == "" {
		if prev != "" {
			c.CloseToast(updateToastID)
		}
		return
	}
	c.AddToast(toast)
}

// updateHintTip is the sidebar hint's one line for the update's state.
func updateHintTip(st *updateCheckState) string {
	tip := i18n.Tf("New version %s available · Click to update", "发现新版本 %s · 点击更新", st.available)
	switch {
	case st.installed:
		tip = i18n.T("Update ready · Click to relaunch", "新版本已就绪 · 点击重启")
	case st.installing:
		tip = i18n.Tf("Downloading update %d%%", "正在下载更新 %d%%", st.progress)
	case st.installFailed != "":
		tip = i18n.Tf("Update failed: %s · Click to retry", "更新失败：%s · 点击重试", st.installFailed)
	}
	return tip
}

func updateHintIcon(st *updateCheckState) *ui.SVG {
	ic := jui.IconDownload
	switch {
	case st.installed:
		ic = jui.IconCheck
	case st.installing:
	case st.installFailed != "":
		ic = jui.IconAlert
	}
	return ic
}

func (a *App) sidebarUpdateHint() ui.Element {
	st := &a.updateCheck
	tip := sel(a, func() string { return updateHintTip(st) })
	ic := sel(a, func() *ui.SVG { return updateHintIcon(st) })
	b := ui.ButtonBase().Style(s.Padding(2, 4), s.Radius(5), s.Hover(s.Background(s.Palette.SurfaceHover))).Label("sidebar update hint").Tooltip(tip)
	b.Children(func() {
		ui.Icon(ic).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
	})
	b.OnClick(func() {
		switch {
		case st.installed:
			relaunchApp()
		case st.installing:
		case st.release != nil:
			a.startInstall(st, st.release)
		default:
			a.installUpdate(st)
		}
	})
	return b
}

// updateStatusSignature names everything the status row shows, so the row
// remounts as the check, the download and the result move.
func updateStatusSignature(st *updateCheckState) string {
	return fmt.Sprintf("%t|%t|%t|%s|%s|%d|%t|%s",
		st.checking, st.failed, st.upToDate, st.available, st.err,
		st.progress, st.installed, st.installFailed)
}

func updateStatusText(st *updateCheckState, version string) (text, tip string, ic *ui.SVG, color s.Color, ok bool) {
	text, tip = "", ""
	ic = jui.IconCheck
	color = s.Palette.TextMuted
	ok = true
	switch {
	case st.checking:
		text, tip = "正在检查更新…", "正在检查更新"
	case st.installing:
		text = fmt.Sprintf("正在下载更新 %d%%", st.progress)
		tip = text
		ic, color = jui.IconDownload, s.Palette.Accent
	case st.installed:
		text, tip = "新版本已就绪", "新版本 "+st.available+" 已就绪，重启后生效"
		ic, color = jui.IconCheck, s.Palette.Accent
	case st.installFailed != "":
		text, tip = "安装更新失败："+st.installFailed, "安装更新失败："+st.installFailed
		ic, color = jui.IconAlert, s.Palette.Danger
	case st.failed:
		text, tip = "暂时无法检查更新", "暂时无法检查更新："+st.err
		ic, color = jui.IconAlert, s.Palette.Danger
	case st.upToDate:
		text, tip = "已是最新版本", "当前版本 "+version
	case st.available != "":
		text, tip = "发现新版本 "+st.available, "发现新版本 "+st.available
		ic, color = jui.IconDownload, s.Palette.Accent
	default:
		ok = false
	}
	return text, tip, ic, color, ok
}

func (a *App) updateStatusRow(st *updateCheckState, version string) {
	if st == nil {
		return
	}
	signature := sel(a, func() string { return updateStatusSignature(st) })
	ui.Dynamic(func() {
		_ = signature.Get()
		text, tip, ic, color, ok := updateStatusText(st, version)
		if !ok {
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
			ui.Show(st.checking, func() {
				a.spinner("update check", color)
			}, func() {
				ui.Icon(ic).Style(s.FontSize(11), s.TextColor(color)).Tooltip(tip)
			})
			ui.Text(text).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(color), s.SingleLine(true), s.MinWidth(0), s.Grow(1), s.Ellipsis("…")).Tooltip(tip)
			switch {
			case st.checking || st.installing:
			case st.installed:
				btn := actionButton(actionPrimary, "重启", "relaunch app", "重启 jijm 以完成更新", false, func() { relaunchApp() })
				btn.Style(s.Padding(3, 8))
			case st.installFailed != "":
				btn := actionButton(actionPrimary, "重试", "install update", "重新下载并安装更新", false, func() { a.installUpdate(st) })
				btn.Style(s.Padding(3, 8))
			case st.failed:
				btn := actionButton(actionNeutral, "重试", "retry update check", "重新检查更新", false, func() { a.checkUpdates(st) })
				btn.Style(s.Padding(3, 8), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
			case st.available != "":
				install := actionButton(actionPrimary, "更新", "install update", "下载并安装新版本", false, func() { a.installUpdate(st) })
				install.Style(s.Padding(3, 8))
				notes := actionButton(actionNeutral, "更新说明", "open update window", "查看更新说明", false, openUpdateWindow)
				notes.Style(s.Padding(3, 8), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
			}
		})
	})
}

func (a *App) runningVersion() string {
	version := ""
	if a.appVersion != nil {
		version = a.appVersion()
	} else {
		version = mygo.App.Version()
	}
	if version == "" {
		return "dev"
	}
	return version
}

func (a *App) startInstall(st *updateCheckState, release *updateRelease) {
	if st == nil || release == nil {
		return
	}
	st.installing = true
	st.progress = 0
	st.installFailed = ""
	if release.install == nil {
		st.installing = false
		st.installFailed = "更新源未提供安装包"
		a.publishUI()
		return
	}
	st.release = release
	a.submit(func() {})
	a.publishUI()
	a.runAsync(func() {
		ctx, cancel := context.WithTimeout(context.Background(), updateInstallTimeout)
		defer cancel()
		err := release.install(ctx, func(downloaded, total int64) {
			if total <= 0 {
				return
			}
			pct := int(downloaded * 100 / total)
			if pct < 0 {
				pct = 0
			}
			if pct > 100 {
				pct = 100
			}
			a.submit(func() {
				if st.installing {
					st.progress = pct
					a.publishUI()
				}
			})
		})
		a.submit(func() {
			st.installing = false
			if err != nil {
				st.installFailed = err.Error()
				a.publishUI()
				return
			}
			st.progress = 100
			st.installed = true
			st.installFailed = ""
			a.publishUI()
			relaunchApp()
		})
	})
}

func (a *App) installUpdate(st *updateCheckState) {
	if st == nil || st.checking || st.installing || st.installed || st.available == "" {
		return
	}
	st.installing = true
	st.progress = 0
	st.installFailed = ""
	a.submit(func() {})
	a.publishUI()
	a.runAsync(func() {
		ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
		defer cancel()
		release, err := fetchUpdateRelease(ctx)
		a.submit(func() {
			switch {
			case err != nil && st.release != nil && st.release.version == st.available:
				a.startInstall(st, st.release)
			case err != nil:
				st.installing = false
				st.installFailed = err.Error()
			case release == nil:
				st.installing = false
				st.progress = 0
				st.available = ""
				st.release = nil
				st.upToDate = true
				st.failed = false
				st.err = ""
			case release.version != st.available:
				st.installing = false
				st.progress = 0
				st.available = release.version
				st.release = release
				st.upToDate = false
				st.failed = false
				st.err = ""
			default:
				a.startInstall(st, release)
			}
			a.publishUI()
		})
	})
}

func (a *App) checkUpdates(st *updateCheckState) {
	if st == nil || st.checking || st.installing || st.installed {
		return
	}
	enabled := a.updaterEnabled
	if enabled == nil {
		enabled = mygo.Updater.Enabled
	}
	if !enabled() {
		a.notify("未配置更新源（当前版本 "+a.runningVersion()+"）", true)
		return
	}
	st.checking = true
	st.failed, st.upToDate = false, false
	st.available, st.err, st.release, st.installFailed = "", "", nil, ""
	a.submit(func() {})
	a.publishUI()
	a.runAsync(func() {
		ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
		defer cancel()
		release, err := fetchUpdateRelease(ctx)
		a.submit(func() {
			st.checking = false
			if st.installing || st.installed {
				a.publishUI()
				return
			}
			switch {
			case err != nil:
				st.failed = true
				st.err = err.Error()
				st.available = ""
				st.release = nil
			case release == nil:
				st.upToDate = true
			default:
				st.available = release.version
				st.release = release
			}
			a.publishUI()
		})
	})
}

func (a *App) WatchUpdates() {
	if a.updateUnwatch != nil {
		a.updateUnwatch()
		a.updateUnwatch = nil
	}
	a.updateUnwatch = watchUpdateFeed(func() {
		a.submit(func() { a.mirrorUpdateFeed(feedUpdateVersion()) })
	})
	a.mirrorUpdateFeed(feedUpdateVersion())
}

func (a *App) mirrorUpdateFeed(version string) {
	st := &a.updateCheck
	if st.installing || st.installed {
		return
	}
	if version == "" || version == a.runningVersion() {
		if st.available != "" || st.release != nil {
			st.available, st.release, st.installFailed = "", nil, ""
			st.upToDate, st.failed, st.err = true, false, ""
			a.publishUI()
		}
		return
	}
	if st.available == version {
		return
	}
	st.available, st.release, st.installFailed = version, nil, ""
	st.upToDate, st.failed, st.err = false, false, ""
	a.publishUI()
}
