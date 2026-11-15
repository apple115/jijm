package app

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
)

// updateCheckTimeout bounds one manual update check, so a feed that never
// answers leaves a failure with a retry instead of a spinner forever.
const updateCheckTimeout = 20 * time.Second

// checkUpdateRelease and openUpdateWindow are seams for tests. Production
// checks the same feed the native updater uses and opens its window when a
// release is found.
var (
	checkUpdateRelease = mygo.Updater.Check
	openUpdateWindow   = updater.CheckForUpdates
)

// updateCheckState is one check's outcome, kept across frames by the update
// entry. It lives on the UI thread.
type updateCheckState struct {
	checking  bool
	failed    bool
	upToDate  bool
	available string // the version a check found, "" for none
	err       string // why the last check failed
}

// updatePane is the sidebar's update entry: the version this build runs and
// a click that checks for updates, then the last check's outcome inline. It
// asks Enabled only when clicked, so drawing a frame never probes the
// install location, and a build without an update feed says so instead of
// opening an empty update window.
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
	// The check's outcome follows the entry across frames, which keeps a
	// failure and its retry visible instead of fading like a toast.
	st := ui.Local[updateCheckState](b, "update check", func() updateCheckState {
		return updateCheckState{}
	})
	b.Children(func() {
		if narrow {
			ui.Icon(c, iconDownload).FontSize(10).TextColor(t.TextMuted)
			ui.Text(c, version).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
				SingleLine().MinWidth(0).Grow(1)
			return
		}
		ui.Icon(c, iconDownload).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, version).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
			SingleLine().MinWidth(0).Grow(1)
		ui.Icon(c, iconRefresh).FontSize(11).TextColor(t.TextMuted)
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() && st != nil && !st.checking {
		a.checkUpdates(st)
	}
	a.updateStatusRow(c, st, narrow, version)
}

// updateStatusRow is the persistent result of the last check: checking,
// failed with a retry, up to date, or a found release. In the narrow rail
// only one glyph fits, so the same words live in its tooltip.
func (a *App) updateStatusRow(c *ui.Context, st *updateCheckState, narrow bool, version string) {
	if st == nil {
		return
	}
	t := c.Theme()
	text, tip, label := "", "", ""
	ic := iconCheck
	color := t.TextMuted
	switch {
	case st.checking:
		text, tip, label = "正在检查更新…", "正在检查更新", "update check running"
	case st.failed:
		text, tip, label = "暂时无法检查更新", "暂时无法检查更新："+st.err, "update check failed"
		ic, color = iconAlert, t.Danger
	case st.upToDate:
		text, tip, label = "已是最新版本", "当前版本 "+version+"，已是最新版本", "update check up to date"
	case st.available != "":
		text, tip, label = "发现新版本 "+st.available, "发现新版本 "+st.available, "update available"
		ic, color = iconDownload, t.Accent
	default:
		return
	}

	if narrow {
		b := ui.ButtonBase(c).Padding(5).Radius(6).Label(label).Tooltip(tip)
		b.Children(func() {
			if st.checking {
				a.spinner(c, "update check", color)
				return
			}
			ui.Icon(c, ic).FontSize(11).TextColor(color)
		})
		if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			switch {
			case st.failed:
				a.checkUpdates(st)
			case st.available != "":
				openUpdateWindow()
			}
		}
		return
	}

	ui.Row(c).FillWidth().Padding(0, 14).Gap(4).AlignItems(ui.Center).Children(func() {
		if st.checking {
			a.spinner(c, "update check", color)
		} else {
			ui.Icon(c, ic).FontSize(11).TextColor(color).Tooltip(tip)
		}
		ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(color).SingleLine().
			MinWidth(0).Grow(1).Ellipsis("…").Tooltip(tip)
		switch {
		case st.failed:
			btn := actionButton(c, actionNeutral, "重试", "retry update check",
				"重新检查更新", false, func() { a.checkUpdates(st) })
			btn.Padding(3, 8).BorderWidth(0.5).BorderColor(t.Border)
		case st.available != "":
			btn := actionButton(c, actionPrimary, "查看", "open update window",
				"打开更新窗口", false, openUpdateWindow)
			btn.Padding(3, 8)
		}
	})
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

// checkUpdates checks the feed this build updates from. Without a feed the
// entry reports why, and no window or download starts. The result stays in
// st, so a failure offers a retry instead of a toast.
func (a *App) checkUpdates(st *updateCheckState) {
	if st == nil || st.checking {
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
	if a.openUpdater != nil {
		a.openUpdater()
		return
	}
	st.checking = true
	st.failed, st.upToDate, st.available, st.err = false, false, "", ""
	// The click that started the check was handled while this frame was
	// building, so ask for another one to show the checking state.
	a.submit(func() {})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
		defer cancel()
		update, err := checkUpdateRelease(ctx)
		a.submit(func() {
			st.checking = false
			switch {
			case err != nil:
				st.failed = true
				st.err = err.Error()
			case update == nil:
				st.upToDate = true
			default:
				st.available = update.Version
				// The native window carries the notes and installs it.
				openUpdateWindow()
			}
		})
	}()
}
