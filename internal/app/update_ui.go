package app

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
)

// updatePane is the sidebar's update entry: the version this build runs and
// a click that opens the signed updater. It asks Enabled only when clicked,
// so drawing a frame never probes the install location, and a build without
// an update feed says so instead of opening an empty update window.
func (a *App) updatePane(c *ui.Context) {
	t := c.Theme()
	version := a.runningVersion()
	// The sidebar is 59 DIP at a 380 DIP window, where two icons and the
	// version do not fit. The version alone still names the entry there.
	narrow := a.sidebarWidth < 100
	padding, gap := float32(14), float32(8)
	if narrow {
		padding, gap = 6, 4
	}
	b := ui.ButtonBase(c).FillWidth().Padding(8, padding).Gap(gap).
		Label("check for updates").
		Tooltip("检查更新 · 当前版本 " + version)
	b.Children(func() {
		if narrow {
			ui.Icon(c, iconDownload).FontSize(10).TextColor(t.TextMuted)
			ui.Text(c, version).FontSize(11).TextColor(t.TextMuted).
				SingleLine().MinWidth(0).Grow(1)
			return
		}
		ui.Icon(c, iconDownload).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, version).FontSize(12).TextColor(t.TextMuted).
			SingleLine().MinWidth(0).Grow(1)
		ui.Icon(c, iconRefresh).FontSize(11).TextColor(t.TextMuted)
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.checkUpdates()
	}
}

// runningVersion is the version the bundle reports; an unpackaged build has
// none, so the entry says dev rather than inventing a release number.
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

// checkUpdates opens the native updater only when this build can replace
// itself. Without a feed the entry reports why, and no window or download
// starts.
func (a *App) checkUpdates() {
	enabled := a.updaterEnabled
	if enabled == nil {
		enabled = mygo.Updater.Enabled
	}
	if !enabled() {
		a.notify("未配置更新源（当前版本 "+a.runningVersion()+"）", true)
		return
	}
	if a.openUpdater != nil {
		a.openUpdater()
		return
	}
	updater.CheckForUpdates()
}
