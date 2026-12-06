package settings

import (
	"strings"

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

func pathsSection(c *ui.Context, m Model, dispatch func(Command)) {
	ui.Column(c).FillWidth().Gap(24).Children(func() {
		ui.Column(c).FillWidth().Gap(16).Children(func() {
			groupHeading(c, m, "程序位置")
			programPaths(c, m, dispatch)
		})
		ui.Column(c).FillWidth().Gap(16).Children(func() {
			groupHeading(c, m, "GitHub")
			githubPaths(c, m, dispatch)
		})
	})
}

func programPaths(c *ui.Context, m Model, dispatch func(Command)) {
	ui.Column(c).FillWidth().Gap(16).Label("program paths").Children(func() {
		pathRow(c, m, jui.IconServer, "hc", PathHC, "hc path", "选择 hc 可执行文件", m.Paths.HC, m.Paths.HCRestart, dispatch)
		pathRow(c, m, jui.IconTerminal, "claude", PathClaude, "claude path", "选择 claude 可执行文件", m.Paths.Claude, true, dispatch)
		formHelp(c, m, "路径会即时保存；claude CLI 的改动在重启 jijm 后生效")
		terminalPresetsSection(c, m, dispatch)
	})
}

func githubPaths(c *ui.Context, m Model, dispatch func(Command)) {
	ui.Column(c).FillWidth().Gap(16).Label("github paths").Children(func() {
		pathRow(c, m, jui.IconGithub, "gh", PathGitHub, "gh path", "选择 gh 可执行文件", m.Paths.GitHub, false, dispatch)
		pathRow(c, m, jui.IconRepo, "repos", PathRepos, "github repos path", "选择仓库文件夹", m.Paths.Repos, false, dispatch)
		formHelp(c, m, "仓库文件夹中的一级子目录会被扫描；默认 ~/Develop")
	})
}

func pathRow(c *ui.Context, m Model, ic *ui.SVG, name string, target PathTarget, fieldLabel, browseTip, value string, restart bool, dispatch func(Command)) {
	t := c.Theme()
	configured := strings.TrimSpace(value) != ""
	formRow(c, m, name+" path row", pathName(name)+" 路径", func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, ic).FontSize(13).TextColor(t.TextMuted).Width(16).Shrink(0).Tooltip(fieldLabel)
			placeholder := "自动检测"
			if target == PathRepos {
				placeholder = "默认 ~/Develop"
			}
			color := t.TextMuted
			if configured {
				color = t.Text
			}
			field := ui.TextInputBase(c, &value).Label(fieldLabel).ReadOnly(true).Placeholder(placeholder).
				FontSize(m.textSize(TextInterface, 1)).Font("monospace").TextColor(color).
				BorderWidth(0.5).BorderColor(t.Border).Radius(6).Padding(0, 8).
				MinWidth(0).Grow(1).Height(30)
			if path := strings.TrimSpace(value); path != "" {
				field.Tooltip(path)
			}
			iconButton(c, jui.IconFolder, "browse "+name, browseTip, false, func() {
				dispatch(BrowsePath{Target: target})
			})
			iconButton(c, jui.IconRefresh, "detect "+name, "自动检测 "+pathName(name), false, func() {
				dispatch(DetectPath{Target: target})
			})
			iconButton(c, jui.IconTrash, "reset "+name, "重置 "+pathName(name)+" 为自动检测", !configured, func() {
				dispatch(ResetPath{Target: target})
			})
		})
		if restart {
			formHelp(c, m, "修改后需重启 jijm 生效")
		} else if !configured {
			formHelp(c, m, "留空时自动检测")
		}
	})
}
