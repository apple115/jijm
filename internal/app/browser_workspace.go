package app

import "github.com/egoist/mygo/ui"

// The embedded page has its own inspector, not the host window's inspector.
// mygo forwards these Page methods to the native WebView on each platform.
type browserDevTools interface {
	OpenDevTools()
	CloseDevTools()
	IsDevToolsOpened() bool
}

func (a *App) browserWorkspaceTools(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Label("browser workspace tools").Gap(6).Padding(6, 12).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconGlobe).FontSize(11).TextColor(t.TextMuted)
		ui.Text(c, a.browser.url).SingleLine().Grow(1).FontSize(12).Tooltip(a.browser.url)
		if dev, ok := a.browser.pane.(browserDevTools); ok {
			color := t.TextMuted
			if dev.IsDevToolsOpened() {
				color = t.Accent
			}
			iconButtonTinted(c, iconTerminal, "browser devtools", "开发者工具", color, false, func() {
				if dev.IsDevToolsOpened() {
					dev.CloseDevTools()
				} else {
					dev.OpenDevTools()
				}
			})
		}
	})
}
