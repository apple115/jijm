package settings

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func pathName(name string) string {
	switch name {
	case "claude":
		return "claude"
	case "gh":
		return "gh"
	case "repos":
		return "仓库"
	default:
		return "hc"
	}
}

func pathsSection(m Model, dispatch func(Command)) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(24)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
			groupHeading(m, "程序位置")
			programPaths(m, dispatch)
		})
		ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
			groupHeading(m, "GitHub")
			githubPaths(m, dispatch)
		})
	})
}

func programPaths(m Model, dispatch func(Command)) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Label("program paths").Children(func() {
		pathRow(m, jui.IconServer, "hc", PathHC, "hc path", "选择 hc 可执行文件", m.Paths.HC, m.Paths.HCRestart, dispatch)
		pathRow(m, jui.IconTerminal, "claude", PathClaude, "claude path", "选择 claude 可执行文件", m.Paths.Claude, true, dispatch)
		formHelp(m, "路径会即时保存；claude CLI 的改动在重启 jijm 后生效")
		terminalPresetsSection(m, dispatch)
	})
}

func githubPaths(m Model, dispatch func(Command)) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Label("github paths").Children(func() {
		pathRow(m, jui.IconGithub, "gh", PathGitHub, "gh path", "选择 gh 可执行文件", m.Paths.GitHub, false, dispatch)
		pathRow(m, jui.IconRepo, "repos", PathRepos, "github repos path", "选择仓库文件夹", m.Paths.Repos, false, dispatch)
		formHelp(m, "仓库文件夹中的一级子目录会被扫描；默认 ~/Develop")
	})
}

func pathRow(m Model, ic *ui.SVG, name string, target PathTarget, fieldLabel, browseTip, value string, restart bool, dispatch func(Command)) {
	configured := strings.TrimSpace(value) != ""
	formRow(m, name+" path row", pathName(name)+" 路径", func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Icon(ic).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.Width(16), s.NoShrink(true)).Tooltip(fieldLabel)
			placeholder := "自动检测"
			if target == PathRepos {
				placeholder = "默认 ~/Develop"
			}
			color := s.Palette.TextMuted
			if configured {
				color = s.Palette.Text
			}
			valueSig := ui.NewSignal(value)
			field := ui.TextInputBase(valueSig).Placeholder(placeholder).Label(fieldLabel).ReadOnly(true).
				Style(s.FontSize(m.textSize(TextInterface, 1)), s.Font("monospace"), s.TextColor(color), s.BorderWidth(0.5), s.BorderColor(s.Palette.
					Border), s.Radius(6), s.Padding(0, 8), s.MinWidth(0), s.Grow(1), s.Height(30))
			if path := strings.TrimSpace(value); path != "" {
				field.Tooltip(path)
			}
			iconButton(jui.IconFolder, "browse "+name, browseTip, false, func() {
				dispatch(BrowsePath{Target: target})
			})
			iconButton(jui.IconRefresh, "detect "+name, "自动检测 "+pathName(name), false, func() {
				dispatch(DetectPath{Target: target})
			})
			iconButton(jui.IconTrash, "reset "+name, "重置 "+pathName(name)+" 为自动检测", !configured, func() {
				dispatch(ResetPath{Target: target})
			})
		})
		if restart {
			formHelp(m, "修改后需重启 jijm 生效")
		} else if !configured {
			formHelp(m, "留空时自动检测")
		}
	})
}
