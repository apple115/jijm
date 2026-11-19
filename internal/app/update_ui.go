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

// updateCheckState is one check's outcome. It lives on the App so Settings →
// About and the sidebar hint read the same result, and on the UI thread.
type updateCheckState struct {
	checking  bool
	failed    bool
	upToDate  bool
	available string // the version a check found, "" for none
	err       string // why the last check failed
}

// sidebarUpdateHint is the footer's only update mark: one quiet download
// glyph while the last check has a release to offer, opening Settings → About.
// Without a release it draws nothing, so the footer keeps its archive entry
// and connection mark alone. It carries no version and no visible word.
func (a *App) sidebarUpdateHint(c *ui.Context) ui.Element {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(2, 4).Radius(5).Label("sidebar update hint").
		Tooltip("发现新版本 " + a.updateCheck.available + " · 打开设置")
	b.Children(func() {
		// The sidebar remaps Accent to a paper fill, so the hint uses the same
		// quiet ink as 归档; it must stay visible without becoming a badge.
		ui.Icon(c, iconDownload).FontSize(10).TextColor(t.TextMuted)
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.openSettingsAbout()
	}
	return b
}

// openSettingsAbout shows the page that now carries the version and the
// update check. Settings already open keeps its drafts and only switches the
// page.
func (a *App) openSettingsAbout() {
	if !a.settingsOpen {
		a.openSettings()
	} else if a.settingsForm.section == settingsSectionProjects {
		a.leaveProjectSettings()
	}
	a.settingsForm.section = settingsSectionAbout
}

// updateStatusRow is the persistent result of the last check on the About
// page: checking, failed with a retry, up to date, or a found release.
func (a *App) updateStatusRow(c *ui.Context, st *updateCheckState, version string) {
	if st == nil {
		return
	}
	t := c.Theme()
	text, tip := "", ""
	ic := iconCheck
	color := t.TextMuted
	switch {
	case st.checking:
		text, tip = "正在检查更新…", "正在检查更新"
	case st.failed:
		text, tip = "暂时无法检查更新", "暂时无法检查更新："+st.err
		ic, color = iconAlert, t.Danger
	case st.upToDate:
		text, tip = "已是最新版本", "当前版本 "+version+"，已是最新版本"
	case st.available != "":
		text, tip = "发现新版本 "+st.available, "发现新版本 "+st.available
		ic, color = iconDownload, t.Accent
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
