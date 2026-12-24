package app

import (
	"slices"
	"strings"
	"time"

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

// syncIPadToolsDrawer mirrors the desktop tools card's visibility into
// the iPad stage's drawer flag, so the shared toggles (Git, Changes)
// open and close the iPad drawer exactly as they open and close the
// desktop card. On phones the flag is unused.
func (a *App) syncIPadToolsDrawer() {
	if a.mobileMode {
		a.mobileUI.ipadShowTools = a.chatToolsVisible()
	}
}

func (a *App) toggleChatTools() {
	a.toggleGitPanel()
	a.syncIPadToolsDrawer()
	a.publishUI()
}

func (a *App) chatToolHeader(label string, controls func()) {
	ui.Row().Label(label).Style(s.Width(s.Fill), s.Height(32), s.NoShrink(true), s.Padding(0, jui.Space8, 0, jui.Space12), s.Gap(jui.Space4), s.Align(s.Center)).DragWindow().Children(func() {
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
			case inspectorAgentChanges:
				a.agentChangesPanel()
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
		cur := sel(a, func() string {
			if a.git.chatTree {
				return "tree"
			}
			if a.git.historyTab {
				return "history"
			}
			return "changes"
		})
		ui.Row().Label("chat tools toolbar").Style(s.Width(s.Fill), s.Height(32), s.NoShrink(true), s.Padding(0, jui.Space12, 0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center)).DragWindow().Children(func() {
			ui.Row().Label("chat tools tabs").Style(s.Height(22), s.Padding(0, jui.SpaceTight), s.Radius(jui.RadiusSM), s.Background(s.Palette.SurfaceHover), s.Gap(jui.SpaceTight), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				miniTab := func(label, text, key string, fn func()) {
					b := ui.ButtonBase().KeepFocus().Label(label).Style(s.Height(18), s.Padding(0, jui.Space8), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center),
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
				miniTab("git tab tree", "Tree", "tree", func() { a.switchChatGitTree() })
			})
			ui.DynamicOn(cur.Get, func(tab string) {
				if tab == "tree" {
					a.chatGitTreeSearch()
					return
				}
				ui.Row().Style(s.Grow(1))
			})
			iconButton(jui.IconRefresh, "refresh git", i18n.T("Refresh", "刷新"), false, a.refreshGitPanel)
			iconButton(iconClose, "close chat tools", i18n.T("Close panel", "收起面板"), false, a.toggleChatTools).Style(s.NoShrink(true))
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
			ui.Text(message).Style(s.Padding(jui.Space16), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		}, func() {
			ui.DynamicOn(cur.Get, func(tab string) {
				switch tab {
				case "history":
					a.chatGitHistoryPane()
				case "tree":
					a.chatGitTreePane()
				default:
					a.chatGitChangesPane()
				}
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
	hasEntries := sel(a, func() bool { return len(a.git.data.Status.Entries) > 0 })
	ui.Show(hasEntries, func() {
		ui.ScrollView().Label("git change list").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space4, jui.Space4, jui.Space8, jui.Space4)).Children(func() {
				ui.For(entries, func(e model.Entry) string {
					if e.Orig != "" {
						return e.Orig + "\x00" + e.Path
					}
					return e.Path
				}, func(e model.Entry) {
					a.gitChangeRow(e)
					showPatch := sel(a, func() bool { return !a.git.allChanges && a.git.selectedPath == e.Path })
					ui.Show(showPatch, func() {
						a.chatGitInlinePatch(e.Path)
					})
				})
			})
		})
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space4), s.Padding(jui.Space16)).Children(func() {
			ui.Text(i18n.T("Working tree clean", "工作区干净")).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
			ui.Text(i18n.T("No uncommitted changes", "没有未提交的变更")).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(jui.InkTertiaryColor(t)))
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

// chatGitHistoryPane is the card's history: collapsed by default, one
// scroll. A commit expands to its changed files under its row; a file
// expands to its patch under the file row.
func (a *App) chatGitHistoryPane() {
	items := selFunc(a, func() []gitLogListItem {
		return gitLogListItems(slices.Clone(a.git.data.Log.Commits), time.Now())
	}, slices.Equal)
	hasCommits := sel(a, func() bool { return len(a.git.data.Log.Commits) > 0 })
	logLoading := sel(a, func() bool { return a.git.logLoading })
	logErr := sel(a, func() string { return a.git.logErr })
	truncated := sel(a, func() bool { return a.git.data.Log.Truncated })
	limit := sel(a, func() int { return a.currentLogLimit() })
	ui.Show(hasCommits, func() {
		ui.ScrollView().Label("chat git history").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space4, jui.Space4, jui.Space8, jui.Space4)).Children(func() {
				ui.For(items, func(it gitLogListItem) string { return it.commit.Hash }, func(it gitLogListItem) {
					if it.day != "" {
						gitDayCaption(it.day)
					}
					commit := it.commit
					expanded := sel(a, func() bool { return commit.Hash != "" && commit.Hash == a.git.selectedCommit.Hash })
					row := a.gitLogCommitRowDynamic(commit, func() bool { return expanded.Get() }, true, time.Now())
					row.OnClick(func() {
						a.selectGitCommit(commit)
						a.publishUI()
					})
					ui.Show(expanded, func() {
						a.chatGitCommitExpansion()
					})
				})
				ui.Dynamic(func() {
					if logErrText := logErr.Get(); logErrText != "" {
						ui.Text(logErrText).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.Danger), s.Padding(jui.Space8, jui.Space8))
					}
					if truncated.Get() && limit.Get() < gitLogMax {
						moreLoading := logLoading.Get()
						more := ui.ButtonBase().Label("load more git log").Style(s.Width(s.Fill), s.Height(30), s.Radius(jui.RadiusSM), s.Margin(4, 0, 0, 0), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8),
							s.When(!moreLoading, s.Hover(s.Background(s.Palette.SurfaceHover)))).
							Disabled(moreLoading)
						more.Children(func() {
							if moreLoading {
								a.spinner("git-log-more", s.Palette.TextMuted)
								ui.Text("正在加载更多…").Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted))
							} else {
								ui.Text("加载更多历史").Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted))
							}
						})
						more.OnClick(func() {
							a.loadMoreGitLog()
							a.publishUI()
						})
					}
				})
			})
		})
	}, func() {
		ui.Text(i18n.T("No history", "没有历史")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space12, jui.Space12))
	})
}

func (a *App) chatGitCommitExpansion() {
	selectedFile := sel(a, func() int { return a.git.selectedCommitFile })
	loading := sel(a, func() bool { return a.git.diffLoading })
	errText := sel(a, func() string { return a.git.diffErr })
	sections := selFunc(a, func() []gitDiffSection { return slices.Clone(a.git.sections) }, gitDiffSectionsEqual)
	ui.Dynamic(func() {
		a.chatGitCommitFiles(sections.Get(), selectedFile.Get(), loading.Get(), errText.Get())
	})
}

func gitCommitSectionLabel(sec gitDiffSection) string {
	for _, name := range []string{sec.label, sec.path} {
		if name = strings.TrimSpace(name); name != "" {
			return name
		}
	}
	return i18n.T("File", "文件")
}

func (a *App) chatGitCommitFiles(sections []gitDiffSection, selectedFile int, loading bool, errText string) {
	if loading {
		ui.Row().Label("git commit loading").Style(s.Width(s.Fill), s.Height(28), s.Padding(0, jui.Space12, 0, jui.Space32), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			a.spinner("git-diff", s.Palette.TextMuted)
			ui.Text("正在读取 diff…").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
		})
		return
	}
	if errText != "" {
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight), s.Padding(jui.Space4, jui.Space32, jui.Space8, jui.Space12)).Children(func() {
			for _, line := range strings.Split(errText, "\n") {
				ui.Text(line).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.Danger), s.Width(s.Fill)).Selectable()
			}
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				jui.IconButton(jui.IconRefresh, "retry diff", "重试 diff", false, func() {
					a.loadGitDiff()
					a.publishUI()
				}).Style(s.Width(24), s.Height(24))
				ui.Text("重试").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
			})
		})
		return
	}
	if len(sections) == 0 {
		ui.Text(i18n.T("No files changed", "该提交没有文件变更")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space4, jui.Space32, jui.Space8, jui.Space12))
		return
	}
	ui.Column().Label("git commit files").Style(s.Width(s.Fill), s.Padding(0, jui.Space4, jui.Space4, jui.Space8)).Children(func() {
		for i := range sections {
			sec := sections[i]
			open := selectedFile == i+1
			a.chatGitCommitFileRow(sec, i, open)
			if open {
				a.chatGitCommitFilePatch(sec, i)
			}
		}
	})
}

func (a *App) chatGitCommitFileRow(sec gitDiffSection, index int, open bool) {
	name := gitCommitSectionLabel(sec)
	tip := strings.TrimSpace(sec.path)
	if tip == "" {
		tip = name
	}
	dir, file := "", name
	if !strings.Contains(name, " → ") {
		if i := strings.LastIndex(name, "/"); i >= 0 {
			dir, file = name[:i+1], name[i+1:]
		}
	}
	row := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(jui.RowHeightList), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8),
		s.When(open, s.Background(s.Palette.SurfacePressed)),
		s.When(!open, s.Hover(s.Background(s.Palette.SurfaceHover)))).
		Label("git commit file " + name).Tooltip(tip)
	row.Children(func() {
		gitChevron(open, s.Palette.TextMuted)
		spans := make([]ui.Span, 0, 2)
		if dir != "" {
			spans = append(spans, ui.Span{
				Text: dir, Style: s.Of(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.TextMuted)),
			})
		}
		spans = append(spans, ui.Span{
			Text: file, Style: s.Of(s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.Text)),
		})
		ui.Spans(spans).Style(s.SingleLine(true), s.Grow(1), s.MinWidth(0)).Tooltip(tip)
	})
	row.OnClick(func() {
		a.toggleChatGitCommitFile(index)
		a.publishUI()
	})
}

func (a *App) chatGitCommitFilePatch(sec gitDiffSection, index int) {
	ui.Column().Style(s.Width(s.Fill)).Label("git commit diff " + gitCommitSectionLabel(sec)).Children(func() {
		a.gitPatchCommitSection(index)
	})
}

func (a *App) toggleChatGitCommitFile(index int) {
	if a.git.selectedCommit.Hash == "" || index < 0 {
		return
	}
	key := index + 1
	if a.git.selectedCommitFile == key {
		a.git.selectedCommitFile = 0
		return
	}
	a.git.selectedCommitFile = key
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
		a.syncIPadToolsDrawer()
		return
	}
	wasOpen, previousTab := a.git.open, a.inspector.tab
	a.git.open = true
	a.selectInspectorTab(tab)
	if !wasOpen {
		a.refreshInspectorBinding()
	}
	if tab == inspectorGit && (!wasOpen || previousTab != inspectorGit) {
		a.loadGit()
	}
	a.syncIPadToolsDrawer()
	a.publishUI()
}
