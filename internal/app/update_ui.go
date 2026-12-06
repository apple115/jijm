package app

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"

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
	checking      bool
	failed        bool
	upToDate      bool
	available     string
	err           string
	release       *updateRelease
	installing    bool
	progress      int
	installed     bool
	installFailed string
}

func (a *App) sidebarUpdateHint(c *ui.Context) ui.Element {
	t := c.Theme()
	st := &a.updateCheck
	tip := "发现新版本 " + st.available + " · 点击更新"
	ic := jui.IconDownload
	switch {
	case st.installed:
		tip, ic = "新版本已就绪 · 点击重启", jui.IconCheck
	case st.installing:
		tip = fmt.Sprintf("正在下载更新 %d%%", st.progress)
	case st.installFailed != "":
		tip, ic = "更新失败："+st.installFailed+" · 点击重试", jui.IconAlert
	}
	b := ui.ButtonBase(c).Padding(2, 4).Radius(5).Label("sidebar update hint").Tooltip(tip)
	b.Children(func() {
		ui.Icon(c, ic).FontSize(10).TextColor(t.TextMuted)
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		switch {
		case st.installed:
			relaunchApp()
		case st.installing:
		case st.release != nil:
			a.startInstall(st, st.release)
		default:
			a.installUpdate(st)
		}
	}
	return b
}

func (a *App) updateStatusRow(c *ui.Context, st *updateCheckState, version string) {
	if st == nil {
		return
	}
	t := c.Theme()
	text, tip := "", ""
	ic := jui.IconCheck
	color := t.TextMuted
	switch {
	case st.checking:
		text, tip = "正在检查更新…", "正在检查更新"
	case st.installing:
		text = fmt.Sprintf("正在下载更新 %d%%", st.progress)
		tip = text
		ic, color = jui.IconDownload, t.Accent
	case st.installed:
		text, tip = "新版本已就绪", "新版本 "+st.available+" 已就绪，重启后生效"
		ic, color = jui.IconCheck, t.Accent
	case st.installFailed != "":
		text, tip = "安装更新失败："+st.installFailed, "安装更新失败："+st.installFailed
		ic, color = jui.IconAlert, t.Danger
	case st.failed:
		text, tip = "暂时无法检查更新", "暂时无法检查更新："+st.err
		ic, color = jui.IconAlert, t.Danger
	case st.upToDate:
		text, tip = "已是最新版本", "当前版本 "+version+"，已是最新版本"
	case st.available != "":
		text, tip = "发现新版本 "+st.available, "发现新版本 "+st.available
		ic, color = jui.IconDownload, t.Accent
	default:
		return
	}

	ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
		if st.checking {
			a.spinner(c, "update check", color)
		} else {
			ui.Icon(c, ic).FontSize(11).TextColor(color).Tooltip(tip)
		}
		ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(color).SingleLine().
			MinWidth(0).Grow(1).Ellipsis("…").Tooltip(tip)
		switch {
		case st.checking || st.installing:
		case st.installed:
			btn := actionButton(c, actionPrimary, "重启", "relaunch app", "重启 jijm 以完成更新", false, relaunchApp)
			btn.Padding(3, 8)
		case st.installFailed != "":
			btn := actionButton(c, actionPrimary, "重试", "install update", "重新下载并安装更新", false, func() { a.installUpdate(st) })
			btn.Padding(3, 8)
		case st.failed:
			btn := actionButton(c, actionNeutral, "重试", "retry update check", "重新检查更新", false, func() { a.checkUpdates(st) })
			btn.Padding(3, 8).BorderWidth(0.5).BorderColor(t.Border)
		case st.available != "":
			install := actionButton(c, actionPrimary, "更新", "install update", "下载并安装新版本", false, func() { a.installUpdate(st) })
			install.Padding(3, 8)
			notes := actionButton(c, actionNeutral, "更新说明", "open update window", "查看更新说明", false, openUpdateWindow)
			notes.Padding(3, 8).BorderWidth(0.5).BorderColor(t.Border)
		}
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
		return
	}
	st.release = release
	a.submit(func() {})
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
				}
			})
		})
		a.submit(func() {
			st.installing = false
			if err != nil {
				st.installFailed = err.Error()
				return
			}
			st.progress = 100
			st.installed = true
			st.installFailed = ""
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
	a.runAsync(func() {
		ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
		defer cancel()
		release, err := fetchUpdateRelease(ctx)
		a.submit(func() {
			st.checking = false
			if st.installing || st.installed {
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
		}
		return
	}
	if st.available == version {
		return
	}
	st.available, st.release, st.installFailed = version, nil, ""
	st.upToDate, st.failed, st.err = false, false, ""
}
