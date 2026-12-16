package app

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	"jijm/internal/model"
	jui "jijm/internal/ui"
)

type chatGitSummary struct {
	name, repo, worktree, branch, added, removed string
	repos, files                                 int
	warning, tip                                 string
	open                                         bool
	tool                                         inspectorTab
}

func (a *App) chatGitSummary() chatGitSummary {
	summary := chatGitSummary{name: "Git", open: a.chatToolsVisible(), tool: a.inspector.tab}
	summary.repo, summary.worktree = a.chatWorkspaceCrumbs()
	// The card has no title of its own, so the chip beside the composer
	// names what is in it.
	switch a.inspector.tab {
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
		if warning, tip := a.remoteGitWatchWarning(target.link); warning != "" {
			summary.warning, summary.tip = warning, tip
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
	a.toggleGitPanel()
	a.publishUI()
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

func (a *App) chatGitPanel() {
	ui.Column().Label("chat tools").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Label("chat tools toolbar").Style(s.Width(s.Fill), s.Height(32), s.NoShrink(true), s.Padding(0, 10, 0, 8), s.Gap(4), s.Align(s.Center)).DragWindow().Children(func() {
			cur := sel(a, func() string {
				if a.git.historyTab {
					return "history"
				}
				return "changes"
			})
			ui.Row().Label("chat tools tabs").Style(s.Height(22), s.Padding(0, 2), s.Radius(7), s.Background(s.Palette.SurfaceHover), s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				miniTab := func(label, text, key string, fn func()) {
					b := ui.ButtonBase().KeepFocus().Label(label).Style(s.Height(18), s.Padding(0, 7), s.Radius(5), s.Align(s.Center), s.Justify(s.Center),
						s.Background(func() s.Color {
							if cur.Get() == key {
								return s.Palette.Surface
							}
							return s.Transparent
						}),
						s.Hover(s.Background(s.Palette.SurfacePressed)))
					b.Children(func() {
						ui.DynamicOn(cur.Get, func(activeKey string) {
							color := s.Palette.TextMuted
							weight := s.Weight(400)
							if activeKey == key {
								color = s.Palette.Text
								weight = 500
							}
							ui.Text(text).Style(s.FontSize(11), s.TextColor(color), s.FontWeight(weight))
						})
					})
					b.OnClick(func() {
						fn()
						a.publishUI()
					})
				}
				miniTab("git tab changes", "Changes", "changes", func() { a.switchGitHistoryTab(false) })
				miniTab("git tab history", "History", "history", func() { a.switchGitHistoryTab(true) })
			})
			ui.Row().Style(s.Grow(1))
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
		ui.Show(func() bool { return message.Get() != "" }, func() {
			ui.Text(message).Style(s.Padding(14), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		}, func() {
			history := sel(a, func() bool { return a.git.historyTab })
			ui.DynamicOn(history.Get, func(onHistory bool) {
				if onHistory {
					ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
						a.workbenchGitHistory()
						hash := sel(a, func() string { return a.git.selectedCommit.Hash })
						ui.DynamicOn(hash.Get, func(h string) {
							if h == "" {
								return
							}
							ui.ScrollView().Label("chat git diff").Style(s.Width(s.Fill), s.Height(180), s.MinHeight(0)).Children(func() {
								a.gitPatchSectionsWithOptions(h, true)
							})
						})
					})
					return
				}
				a.chatGitChangesPane()
			})
		})
	})
}

// chatGitChangesPane is the card's lightweight change list: plain file rows
// with the selected file's patch flowing directly under its row, no filter
// bar, bulk bar, commit box or enclosing diff card.
func (a *App) chatGitChangesPane() {
	c := ui.Current()
	t := c.Theme()
	entries := selFunc(a, func() []model.Entry { return slices.Clone(a.git.data.Status.Entries) }, slices.Equal)
	selected := sel(a, func() string {
		if a.git.allChanges {
			return "\x00all"
		}
		return a.git.selectedPath
	})
	loading := sel(a, func() bool { return a.git.loading })
	ui.Dynamic(func() {
		list := entries.Get()
		selPath := selected.Get()
		_ = loading.Get()
		if len(list) == 0 {
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(4), s.Padding(16)).Children(func() {
				ui.Text(i18n.T("Working tree clean", "工作区干净")).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
				ui.Text(i18n.T("No uncommitted changes", "没有未提交的变更")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(jui.InkTertiaryColor(t)))
			})
			return
		}
		ui.ScrollView().Label("git change list").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(4, 4, 6, 4)).Children(func() {
				for _, e := range list {
					e := e
					a.gitChangeRow(e)
					if selPath == e.Path {
						a.chatGitInlinePatch(e.Path)
					}
				}
			})
		})
	})
}

// chatGitInlinePatch is one file's patch under its row in the chat card:
// no outer card and no repeated filename band, just the hunks.
func (a *App) chatGitInlinePatch(path string) {
	ui.Column().Style(s.Width(s.Fill)).Label("git change diff " + path).Children(func() {
		a.gitPatchSectionsWithOptions(path, true)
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
	a.publishUI()
}
