package settings

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"

	"jijm/internal/i18n"
)

func pathName(name string) string {
	switch name {
	case "claude":
		return "claude"
	case "gh":
		return "gh"
	case "repos":
		return i18n.T("Repositories", "仓库")
	default:
		return "hc"
	}
}

func pathsSection(m Model, dispatch func(Command)) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space24)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16)).Children(func() {
			groupHeading(m, i18n.T("Binary locations", "程序位置"))
			programPaths(m, dispatch)
		})
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16)).Children(func() {
			groupHeading(m, "GitHub")
			githubPaths(m, dispatch)
		})
	})
}

func programPaths(m Model, dispatch func(Command)) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16)).Label("program paths").Children(func() {
		pathRow(m, jui.IconServer, "hc", PathHC, "hc path", i18n.T("Choose the hc executable", "选择 hc 可执行文件"), m.Paths.HC, m.Paths.HCRestart, dispatch)
		pathRow(m, jui.IconTerminal, "claude", PathClaude, "claude path", i18n.T("Choose the claude executable", "选择 claude 可执行文件"), m.Paths.Claude, true, dispatch)
		terminalPresetsSection(m, dispatch)
	})
}

func githubPaths(m Model, dispatch func(Command)) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space16)).Label("github paths").Children(func() {
		pathRow(m, jui.IconGithub, "gh", PathGitHub, "gh path", i18n.T("Choose the gh executable", "选择 gh 可执行文件"), m.Paths.GitHub, false, dispatch)
		pathRow(m, jui.IconRepo, "repos", PathRepos, "github repos path", i18n.T("Choose the repositories folder", "选择仓库文件夹"), m.Paths.Repos, false, dispatch)
	})
}

func pathRow(m Model, ic *ui.SVG, name string, target PathTarget, fieldLabel, browseTip, value string, _ bool, dispatch func(Command)) {
	t := ui.Current().Theme()
	configured := strings.TrimSpace(value) != ""
	formRow(m, name+" path row", pathName(name)+i18n.T(" path", " 路径"), func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			pageIconBox(ic, pageTextSecondary(t)).Tooltip(fieldLabel)
			placeholder := i18n.T("Auto-detect", "自动检测")
			if target == PathRepos {
				placeholder = i18n.T("Default ~/Develop", "默认 ~/Develop")
			}
			color := pageTextSecondary(t)
			if configured {
				color = pageTextPrimary(t)
			}
			valueSig := ui.NewSignal(value)
			field := ui.TextInputBase(valueSig).Placeholder(placeholder).Label(fieldLabel).ReadOnly(true).
				Style(s.FontSize(14), s.Font("monospace"), s.TextColor(color), s.BorderWidth(0), s.Background(pageSurface(t)), s.Radius(jui.RadiusSM), s.Padding(0, jui.Space12), s.MinWidth(0), s.Grow(1), s.Height(36))
			if path := strings.TrimSpace(value); path != "" {
				field.Tooltip(path)
			}
			revealActions(func() {
				jui.IconButton(jui.IconFolder, "browse "+name, browseTip, false, func() {
					dispatch(BrowsePath{Target: target})
				})
				jui.IconButton(jui.IconRefresh, "detect "+name, i18n.T("Auto-detect ", "自动检测 ")+pathName(name), false, func() {
					dispatch(DetectPath{Target: target})
				})
				jui.IconButton(jui.IconTrash, "reset "+name, i18n.T("Reset ", "重置 ")+pathName(name)+i18n.T(" to auto-detect", " 为自动检测"), !configured, func() {
					dispatch(ResetPath{Target: target})
				})
			})
		})
	})
}
