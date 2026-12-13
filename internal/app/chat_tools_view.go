package app

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

type chatGitSummary struct {
	name, branch, added, removed string
	repos, files                 int
	warning, tip                 string
	open                         bool
	tool                         inspectorTab
}

func (a *App) chatGitSummary() chatGitSummary {
	summary := chatGitSummary{name: "Git", open: a.chatToolsVisible(), tool: a.inspector.tab}
	// The card has no title of its own, so the chip beside the composer
	// names what is in it.
	switch a.inspector.tab {
	case inspectorTerminal:
		summary.name = i18n.T("Terminal", "终端")
		if item := a.terminals.selected; item != nil {
			summary.name = item.name
		}
		return summary
	case inspectorFiles:
		summary.name = i18n.T("Files", "文件")
		return summary
	}
	if p, ok := a.selectedProject(); ok {
		summary.name = p.Name
	}
	data := a.git.data
	cwd, unsupported := a.liveGitTarget()
	if unsupported {
		summary.warning = i18n.T("Manual", "手动刷新")
		summary.tip = i18n.T("Live updates unavailable for this target", "此目标未启用实时监听")
	}
	if live := a.liveGit; live != nil && live.cwd == cwd {
		data.Status, data.Stat = live.status, live.stat
		summary.warning, summary.tip = live.warning, live.tooltip()
	} else if a.chatIsRemote(a.active()) {
		target, ok := a.remoteGitPanelTarget()
		if !ok || !a.git.remote.online || !sameRemoteGitTarget(a.git.remote.target, target) {
			return summary
		}
	} else if target, ok := a.gitTarget(); !ok || !sameGitBase(a.git.req, target) {
		return summary
	}
	summary.branch = data.Status.Branch
	summary.files = len(data.Status.Entries)
	summary.repos = len(a.gitRailRepositories())
	if !data.Stat.Truncated {
		line := strings.TrimSpace(data.Stat.Text)
		if match := gitStatLine.FindStringSubmatch(strings.TrimSpace(line[strings.LastIndexByte(line, '\n')+1:])); match != nil {
			summary.added, summary.removed = match[2], match[3]
		}
	}
	return summary
}

func (a *App) toggleChatTools() {
	if !a.git.open && a.inspector.tab == inspectorTerminal {
		a.openChatTools(inspectorTerminal)
		return
	}
	a.toggleGitPanel()
	a.publishUI()
}

func (a *App) chatGitToggle() {
	b := ui.ButtonBase().KeepFocus().Label("chat git toggle").Tooltip(i18n.T("Git, terminal and files", "Git、终端与文件")).Style(s.AlignSelf(s.Start), s.Height(22), s.NoShrink(true), s.Margin(0, 0, 8, 0), s.Padding(0, 8), s.Gap(6), s.Radius(6), s.Align(s.Center), s.Background(s.Palette.SurfaceHover), s.Hover(s.Background(s.Palette.SurfacePressed)))
	b.Children(func() {
		ui.DynamicOn(sel(a, a.chatGitSummary).Get, func(v chatGitSummary) {
			icon := jui.IconGit
			if v.tool == inspectorTerminal {
				icon = iconTerminal
			}
			ui.Icon(icon).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			text := v.name
			if v.branch != "" {
				text += " / " + v.branch
			}
			tip := text
			if v.tip != "" {
				tip += "\n" + v.tip
			}
			ui.Text(text).Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.MaxWidth(158), s.MinWidth(0), s.Shrink(1), s.SingleLine(true)).Tooltip(tip)
			if v.warning != "" {
				ui.Text("⚠ "+v.warning).Style(s.FontSize(10), s.TextColor(s.Palette.Danger), s.SingleLine(true)).Tooltip(tip)
			}
			if v.repos > 1 {
				ui.Textf("%d repos", v.repos).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
			}
			if v.added != "" {
				ui.Text("+"+v.added).Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(s.Palette.Success))
			}
			if v.removed != "" {
				ui.Text("−"+v.removed).Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(s.Palette.Danger))
			}
			if v.files > 0 {
				label := i18n.Tf("%d files", "%d 文件", v.files)
				if v.files == 1 {
					label = i18n.T("1 file", "1 文件")
				}
				ui.Text(label).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
			}
			arrow := jui.IconChevronRight
			if v.open {
				arrow = jui.IconChevronLeft
			}
			ui.Icon(arrow).Style(s.FontSize(9), s.TextColor(s.Palette.TextMuted))
		})
	})
	b.OnClick(a.toggleChatTools)
}

func (a *App) chatToolHeader(label string, controls func()) {
	ui.Row().Label(label).Style(s.Width(s.Fill), s.Height(32), s.NoShrink(true), s.Padding(0, 8, 0, 12), s.Gap(4), s.Align(s.Center)).DragWindow().Children(func() {
		controls()
		iconButton(iconClose, "close chat tools", i18n.T("Close panel", "收起面板"), false, a.toggleChatTools).Style(s.NoShrink(true))
	})
}

func (a *App) chatTools() {
	// The card holds one tool at a time and says which one itself: Git
	// opens on its branch, Terminal on its session, Files on its path. A
	// strip of tab titles above them would only repeat that.
	tab := sel(a, func() inspectorTab { return a.inspector.tab })
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		ui.DynamicOn(tab.Get, func(current inspectorTab) {
			switch current {
			case inspectorGit:
				a.chatGitPanel()
			case inspectorTerminal:
				ui.Show(sel(a, func() bool {
					return a.chatIsRemote(a.active()) && a.terminals.selected == nil && !a.terminals.picker
				}), a.remoteTerminalPanelView, func() {
					a.chatTerminalPanel()
				})
			case inspectorFiles:
				ui.Column().Label("files panel").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					a.chatToolHeader("files header", func() {
						iconButton(jui.IconArrowLeft, "files up", i18n.T("Up", "上一级"), false, func() { a.filesUp(); a.publishUI() })
						ui.Text(sel(a, a.filesCurrentPath)).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(11), s.TextColor(s.Palette.TextMuted))
						iconButton(jui.IconRefresh, "refresh files", i18n.T("Refresh", "刷新"), false, a.retryFiles)
					})
					ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
						ui.Show(sel(a, func() bool {
							return a.files.req.file == "" && a.files.data.err == "" && !a.files.loading && a.files.req.target.Root != ""
						}), func() { a.filesListBody(false) }, a.workbenchFilesEditor)
					})
				})
			}
		})
	})
}

func (a *App) chatTerminalPanel() {
	if item := a.terminals.selected; item != nil {
		a.terminalPageView(item)
		return
	}
	a.chatToolHeader("terminal list header", func() {
		create := ui.ButtonBase().Label("new terminal").Tooltip(i18n.T("New terminal (⌘T)", "新建终端 (⌘T)")).Style(
			s.Height(24), s.Padding(0, 6), s.Gap(6), s.Align(s.Center), s.Radius(6), s.Hover(s.Background(s.Palette.SurfaceHover)))
		create.Children(func() {
			ui.Icon(iconPlus).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
			ui.Text(i18n.T("New terminal", "新建终端")).Style(s.FontSize(12), s.TextColor(s.Palette.Text))
		})
		create.OnClick(func() {
			a.newTerminalFromSidebar()
			a.publishUI()
		})
		ui.Spacer()
	})
	terms := selFunc(a, a.workbenchTerminals, slices.Equal)
	ui.ScrollView().Style(s.Grow(1), s.Width(s.Fill), s.Padding(8)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			ui.Dynamic(func() {
				for _, term := range terms.Get() {
					term := term
					ui.Row().Style(s.Width(s.Fill), s.Gap(2), s.Align(s.Center)).Children(func() {
						ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							a.workbenchRailRow("open terminal "+terminalRowKey(term), iconTerminal, term.name, 0, false, func() { a.selectTerminal(term) })
						})
						ui.DynamicOn(sel(a, func() bool { return term.phase == shellExited }).Get, func(exited bool) {
							if !exited {
								return
							}
							iconButton(iconClose, "close terminal "+terminalRowKey(term), i18n.T("Close terminal", "关闭终端"), false, func() {
								a.closeShell(term)
								a.publishUI()
							})
						})
					})
				}
			})
			ui.Show(sel(a, func() bool { return a.terminals.picker }), a.terminalHostPickerPanel)
		})
	})
}

func (a *App) chatGitPanel() {
	a.chatToolHeader("git header", func() {
		ui.Icon(jui.IconBranch).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
		ui.Text(sel(a, func() string { return a.git.data.Status.Branch })).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(12), s.Font("monospace"))
		iconButton(jui.IconRefresh, "refresh git", i18n.T("Refresh", "刷新"), false, a.refreshGitPanel)
	})
	a.gitActionNotice()
	message := sel(a, func() string {
		if host, _, blocked := a.inspectorHostUnavailableForActive(inspectorGit); blocked {
			return host + " · " + a.remoteChatHealth().Word()
		}
		if a.git.loading && len(a.git.data.Status.Entries) == 0 {
			return i18n.T("Loading…", "正在加载…")
		}
		if a.git.data.Err != "" && a.git.data.Status.Branch == "" {
			return a.git.data.Err
		}
		if a.git.req.runID == "" {
			return i18n.T("No repository selected", "未选择仓库")
		}
		return ""
	})
	ui.Show(func() bool { return message.Get() != "" }, func() { ui.Text(message).Style(s.Padding(14), s.FontSize(12), s.TextColor(s.Palette.TextMuted)) }, func() {
		a.workbenchGitTabs()
		ui.Show(sel(a, func() bool { return a.git.historyTab }), a.workbenchGitHistory, a.workbenchGitChangesPane)
		patch := sel(a, func() string {
			if a.git.historyTab {
				return a.git.selectedCommit.Hash
			}
			if a.git.allChanges {
				return i18n.T("Changes", "全部改动")
			}
			return a.git.selectedPath
		})
		ui.DynamicOn(patch.Get, func(path string) {
			if path != "" {
				ui.ScrollView().Label("chat git diff").Style(s.Width(s.Fill), s.Height(180), s.MinHeight(0)).Children(func() { a.gitChangeInlinePatch(path, path) })
			}
		})
	})
}

// openChatTools shows the tools card on one tab, whatever the desk was on.
func (a *App) openChatTools(tab inspectorTab) {
	a.settingsOpen = false
	if a.archive.open {
		a.closeArchive()
	}
	if a.workbenchPage != pageChat {
		a.setWorkbenchPage(pageChat)
	}
	if chat := a.activeBotChat(); chat != nil {
		a.git.open = false
		return
	}
	a.git.open = true
	a.selectInspectorTab(tab)
	if tab == inspectorTerminal && a.terminals.selected != nil {
		a.selectTerminal(a.terminals.selected)
	}
	a.publishUI()
}
