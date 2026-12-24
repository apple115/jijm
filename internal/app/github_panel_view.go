package app

import (
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/model"
	jui "jijm/internal/ui"

	"jijm/internal/i18n"
)

func (a *App) openGitHubURL(raw string) {
	c := ui.Current()
	raw = strings.TrimSpace(raw)
	if raw == "" || !ui.SafeToOpen(raw) {
		return
	}
	c.OpenURL(raw)
}

func (a *App) githubPanelView() {
	ui.Show(sel(a, func() bool { return a.github.allRepos }), func() {
		a.githubAllReposView()
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
			a.githubPanelHeader()
			a.githubSegments()
			a.githubBody()
		})
	})
}

func (a *App) githubPanelHeader() {
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(jui.Space8), s.Height(jui.InspectorHeaderHeight), s.Padding(0, jui.Space16), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).Children(func() {
		a.githubRepoSwitcher()
		ui.Spacer()
		ui.Show(sel(a, func() bool { return a.github.loading }), func() {
			a.spinner("github", s.Palette.TextMuted)
		})
		a.githubBranchChip()
	})
}

func (a *App) githubRepoSwitcher() {
	repo := sel(a, func() string { return a.githubRepoLabel() })
	b := ui.ButtonBase().Style(s.Height(24), s.Padding(0, jui.Space4), s.Radius(jui.RadiusXS), s.Gap(jui.Space4), s.MinWidth(0), s.Shrink(1),
		s.Hover(s.Background(s.Palette.SurfaceHover))).Label("github repo switcher").Tooltip(i18n.T("Switch repository", "切换仓库"))
	b.Children(func() {
		ui.Text(repo).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
		ui.Show(sel(a, func() bool {
			r := a.githubRepoLabel()
			return r != "" && r != "GitHub"
		}), func() {
			ui.Text("· GitHub").Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.
				Text), s.SingleLine(true), s.NoShrink(true))
		})
		ui.Icon(jui.IconChevronDown).Style(s.FontSize(9), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
	})
	b.OnClick(func() {
		if !a.github.repoOpen {
			// A fresh open starts from the whole list, not a stale filter.
			a.github.repoQuery = ""
		}
		a.github.repoOpen = !a.github.repoOpen
		a.github.allRepos = false
		if a.github.repoOpen && !a.github.reposLoaded && !a.github.reposLoading {
			a.ensureGitHubRepos()
		}
		a.publishUI()
	})
	ui.PopoverBase(b, a.bindBool(&a.github.repoOpen), func(panel ui.Element) {
		a.githubRepoPopover(panel)
	})
}

// githubBranchChip is the header's right end: the checked-out branch in
// the design's plain mono, with the icon it is drawn by and no pill.
func (a *App) githubBranchChip() {
	c := ui.Current()
	t := c.Theme()
	branch := sel(a, func() string { return a.githubBranchLabel() })
	ui.Row().Style(s.Height(20), s.Gap(jui.Space4), s.Shrink(1), s.MinWidth(0), s.Align(s.Center)).Label("github branch chip").Tooltip(branch).Children(func() {
		ui.Icon(jui.IconBranch).Style(s.FontSize(11), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
		ui.Text(branch).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.MinWidth(0))
	})
}

func (a *App) githubMoreButton() {
	b := ui.ButtonBase().Style(s.Padding(jui.Space4), s.Radius(jui.RadiusSM), s.Hover(s.Background(s.Palette.SurfaceHover))).Label("github more").Tooltip(i18n.T("More", "更多")).Children(func() {
		ui.Icon(jui.IconMore).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
	})
	b.OnClick(func() {
		a.github.moreOpen = !a.github.moreOpen
		a.publishUI()
	})
	ui.PopoverBase(b, a.bindBool(&a.github.moreOpen), func(panel ui.Element) {
		panel.Style(jui.PopoverMotion(), s.Padding(jui.Space4), s.Radius(jui.RadiusSM), s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border), s.Width(210)).
			Label("github more menu")
		panel.Children(func() {
			if login := a.github.data.login; login != "" {
				ui.Row().Style(s.Padding(jui.Space4, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					ui.Icon(jui.IconGithub).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					ui.Text("gh · "+login).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				})
				jui.DialogRule()
			}
			if url := a.githubRepoURL(); url != "" {
				item := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(jui.RowHeightDense), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8),
					s.Hover(s.Background(s.Palette.SurfaceHover))).
					Label("open github repo").Tooltip(url).Children(func() {
					ui.Icon(jui.IconExternal).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
					ui.Text(i18n.T("Open repository on GitHub", "在 GitHub 打开仓库")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true))
				})
				item.OnClick(func() {
					a.github.moreOpen = false
					a.openGitHubURL(url)
					a.publishUI()
				})
			}
			item := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(jui.RowHeightDense), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8),
				s.Hover(s.Background(s.Palette.SurfaceHover))).
				Label("github more refresh").Children(func() {
				ui.Icon(jui.IconRefresh).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
				ui.Text(i18n.T("Refresh", "刷新")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true))
			})
			item.OnClick(func() {
				a.github.moreOpen = false
				a.refreshGitHub()
				a.publishUI()
			})
			settings := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(26), s.Padding(0, jui.Space8), s.Radius(jui.RadiusXS), s.Gap(jui.Space8),
				s.Hover(s.Background(s.Palette.SurfaceHover))).
				Label("github settings").Children(func() {
				ui.Icon(jui.IconGear).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
				ui.Text(i18n.T("Settings", "设置")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true))
			})
			settings.OnClick(func() {
				a.github.moreOpen = false
				a.openSettings()
				a.publishUI()
			})
		})
	})
}

func (a *App) githubRepoPopover(panel ui.Element) {
	c := ui.Current()
	t := c.Theme()
	width := min(float32(360), a.inspectorWidth()-16)
	if width < 240 {
		width = 240
	}
	query := a.bindString(&a.github.repoQuery)
	recent := selFunc(a, func() []model.Repo { return a.filteredGitHubRepos(a.githubRecentRepos()) }, slices.Equal)
	other := selFunc(a, func() []model.Repo { return a.filteredGitHubRepos(a.githubOtherRepos()) }, slices.Equal)
	panel.Style(jui.PopoverMotion(), s.Width(width), s.MaxHeight(430), s.Padding(jui.Space8), s.Radius(jui.RadiusMD),
		s.Background(jui.RaisedSurface(t)), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border)).
		Label("github repo picker").Children(func() {
		ui.Row().Style(s.Height(28), s.Margin(2, 2, 6, 2), s.Padding(0, jui.Space8), s.Gap(jui.Space8), s.Radius(jui.RadiusSM), s.BorderWidth(0.5), s.BorderColor(s.Palette.
			Border), s.Background(s.Palette.
			Surface), s.Align(s.Center)).Children(func() {
			ui.Icon(jui.IconSearch).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			in := ui.TextInput(query).
				Placeholder(i18n.T("Search repositories…", "搜索仓库…")).Label("github repo search")
			in.Style(s.FontSize(textSize(textInterface, 0)), s.MinWidth(0), s.Grow(1))
			in.OnChange(func() {
				a.github.repoQuery = query.Peek()
				a.github.allRepos = false
				a.publishUI()
			})
		})
		ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(310), s.MinHeight(0)).Label("github repo list").Children(func() {
			ui.Dynamic(func() {
				rec := recent.Get()
				oth := other.Get()
				ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight)).Children(func() {
					if len(rec) == 0 && len(oth) == 0 {
						ui.Text(i18n.T("No matching repositories", "没有匹配的仓库")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space8))
					}
					row := 0
					if len(rec) > 0 {
						githubPopLabel(i18n.T("Recent", "最近"), len(rec))
						ui.For(rec, func(repo model.Repo) string { return repo.Path }, func(repo model.Repo) {
							i := row
							row++
							a.githubRepoPopoverRow(repo, i)
						})
					}
					if len(oth) > 0 {
						githubPopLabel(a.githubReposGroupTitle(), len(oth))
						ui.For(oth, func(repo model.Repo) string { return repo.Path }, func(repo model.Repo) {
							i := row
							row++
							a.githubRepoPopoverRow(repo, i)
						})
					}
				})
			})
		})
		ui.Show(sel(a, func() bool { return a.github.reposLoading }), func() {
			ui.Row().Style(s.Padding(jui.Space8, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				a.spinner("github-repos", s.Palette.TextMuted)
				ui.Text(sel(a, func() string { return a.githubReposLoadingText() })).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
			})
		})
		ui.Show(sel(a, func() bool { return a.github.reposErr != "" }), func() {
			ui.Text(sel(a, func() string { return a.github.reposErr })).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.Padding(jui.Space4, jui.Space8)).Tooltip(a.github.reposErr)
		})
		jui.DialogRule()
		footer := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, jui.Space8), s.Radius(jui.RadiusXS), s.Gap(jui.Space8),
			s.Hover(s.Background(s.Palette.SurfaceHover))).
			Label("github all repos").Tooltip(i18n.T("View all repositories", "查看全部仓库")).Children(func() {
			ui.Text(i18n.T("All repositories", "全部仓库")).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(s.Palette.Accent), s.Grow(1))
			ui.Text(strconv.Itoa(len(a.github.repos))).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.Padding(0, jui.Space4), s.Radius(jui.RadiusPill), s.Background(s.Palette.
				SurfaceHover))
			ui.Icon(jui.IconChevronRight).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
		})
		footer.OnClick(func() {
			a.github.repoOpen = false
			a.github.allRepos = true
			a.github.repoQuery = ""
			a.publishUI()
		})
	})
}

func githubPopLabel(text string, count int) {
	ui.Row().Style(s.Padding(jui.Space4, jui.Space8, jui.Space4, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
		ui.Text(text).Style(s.FontSize(textSize(textInterface, -2)), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
		ui.Text(strconv.Itoa(count)).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.Padding(0, jui.Space4), s.Radius(jui.RadiusPill), s.Background(s.Palette.
			SurfaceHover))
	})
}

func (a *App) githubRepoPopoverRow(repo model.Repo, i int) {
	selected := samePath(repo.Path, a.github.selected.Path)
	row := ui.ButtonBase().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(34), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8),
		s.When(selected, s.Background(s.Palette.Accent.Alpha(0.10))),
		s.When(!selected, s.Hover(s.Background(s.Palette.SurfaceHover))), jui.ItemStagger(i), jui.ItemColorMotion()).
		Label("github repo " + repo.Path).Tooltip(repo.Path).Children(func() {
		color := s.Palette.TextMuted
		if selected {
			color = s.Palette.Accent
		}
		ui.Icon(jui.IconRepo).Style(s.FontSize(12), s.TextColor(color))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
			ui.Text(repo.Name).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true))
			ui.Text(a.githubRepoSubtitleText(repo)).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
		if selected {
			ui.Icon(jui.IconCheck).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
		}
	})
	row.OnClick(func() {
		a.selectGitHubRepo(repo.Path)
		a.publishUI()
	})
}

func (a *App) githubSegments() {
	// The design's segmented control: one washi track, the chosen item a
	// white slider inside it, and the counts riding the labels.
	ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Height(48), s.Padding(0, jui.Space16), s.Gap(jui.Space8), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).Children(func() {
		ui.Row().Style(s.Gap(jui.SpaceTight), s.Height(28), s.Padding(jui.Space4), s.Radius(jui.RadiusSM), s.Background(s.Palette.
			SurfaceHover)).Label("github segments track").Children(func() {
			a.githubSegment(githubTabPullRequests, "Pull Requests", "github segment pull requests")
			a.githubSegment(githubTabActions, "Actions", "github segment actions")
			a.githubSegment(githubTabIssues, "Issues", "github segment issues")
		})
		ui.Spacer()
		jui.IconButton(jui.IconRefresh, "refresh github", i18n.T("Refresh PRs, checks, Actions and Issues", "刷新 PR、checks、Actions 和 Issues"),
			a.github.loading, a.refreshGitHub)
		a.githubMoreButton()
	})
}

func (a *App) githubSegment(tab githubTab, text, label string) {
	c := ui.Current()
	t := c.Theme()
	active := sel(a, func() bool { return a.github.tab == tab })
	count := sel(a, func() int { return githubSegmentCount(tab, a.github.data) })
	b := ui.ButtonBase().Style(s.Height(22), s.Padding(0, jui.Space12), s.Radius(jui.RadiusXS),
		// The slider is the only white in the track, so the choice reads at
		// a glance without a border.
		s.When(active, s.Background(jui.RaisedSurface(t))),
		s.When(func() bool { return !active.Get() }, s.Hover(s.Background(s.Palette.SurfaceHover)))).
		Label(label).Children(func() {
		ui.Textf("%s · %d", text, count).Style(s.FontSize(textSize(textInterface, -1)), s.SingleLine(true), s.Dynamic(func() s.Attr {
			if active.Get() {
				return s.Of(s.TextColor(s.Palette.Text), s.FontWeight(s.Weight(500)))
			}
			return s.Of(s.TextColor(s.Palette.TextMuted), s.FontWeight(s.Weight(400)))
		}))
	})
	b.OnClick(func() {
		a.github.tab = tab
		a.publishUI()
	})
}

type githubBodyKind int

const (
	githubBodyHostUpgrade githubBodyKind = iota
	githubBodyHostDomain
	githubBodyOffline
	githubBodyMissing
	githubBodyLogin
	githubBodyNoRepos
	githubBodyError
	githubBodyLoading
	githubBodyNoRemote
	githubBodyQuiet
	githubBodyContent
)

func githubBodyKindOf(a *App) githubBodyKind {
	switch {
	case a.remoteGitHubActive() && a.hostNeedsUpgrade():
		// One prompt for the whole panel: an older host is not probed
		// feature by feature.
		return githubBodyHostUpgrade
	case a.remoteGitHubActive() && a.githubDomainMissing():
		// A same-version host without gh has no GitHub domain; the panel
		// says so once instead of degrading every section.
		return githubBodyHostDomain
	case a.remoteGitHubOffline():
		return githubBodyOffline
	case a.github.data.errKind == githubErrMissing || (a.github.ghErr != "" && a.github.selected.Path == ""):
		return githubBodyMissing
	case a.github.data.errKind == githubErrNotLoggedIn:
		return githubBodyLogin
	case a.github.selected.Path == "":
		return githubBodyNoRepos
	case a.github.data.errKind == githubErrGeneric:
		return githubBodyError
	// A host repository's remote is unknown until its snapshot arrives, so
	// the loader must win over the no-remote state on a first remote read.
	case a.github.loading && a.github.data.loadedAt.IsZero() && a.github.data.errKind == githubErrNone:
		return githubBodyLoading
	case a.github.selected.Remote.String() == "":
		return githubBodyNoRemote
	case a.githubPullRequestQuiet():
		// The design's empty PR page: a pushed branch with nothing open is a
		// settled state, not an action card.
		return githubBodyQuiet
	}
	return githubBodyContent
}

func (a *App) githubBody() {
	kind := sel(a, func() githubBodyKind { return githubBodyKindOf(a) })
	tab := sel(a, func() githubTab { return a.github.tab })
	ui.Dynamic(func() {
		switch kind.Get() {
		case githubBodyHostUpgrade:
			a.githubDisabledState(i18n.T("Host version too old", "host 版本过旧"),
				i18n.T("The remote host jijm version is too old; upgrade to use the GitHub panel", "对方主机的 jijm 版本过旧，升级后才能使用 GitHub 面板"))
			return
		case githubBodyHostDomain:
			a.githubDisabledState(i18n.T("This host does not offer GitHub", "该主机未提供 GitHub"),
				i18n.T("The remote host has no GitHub panel (no gh, or unsupported platform)", "对方主机没有 GitHub 面板（没有 gh 或该平台不提供）"))
			return
		case githubBodyOffline:
			a.githubOfflineState()
			return
		case githubBodyMissing:
			a.githubMissingState()
			return
		case githubBodyLogin:
			a.githubLoginState()
			return
		case githubBodyNoRepos:
			a.githubNoReposState()
			return
		case githubBodyError:
			a.githubErrorState()
			return
		case githubBodyLoading:
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8)).Children(func() {
				a.spinner("github-body", s.Palette.TextMuted)
				ui.Text(i18n.T("Reading GitHub…", "正在读取 GitHub…")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
			})
			return
		case githubBodyNoRemote:
			a.githubNoRemoteState()
			return
		case githubBodyQuiet:
			a.githubQuietState()
			return
		}
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Label("github content").Children(func() {
			ui.Column().Style(s.Width(s.Fill)).Children(func() {
				switch tab.Peek() {
				case githubTabActions:
					a.githubActionsView()
				case githubTabIssues:
					a.githubIssuesView()
				default:
					a.githubPullRequestsView()
				}
			})
		})
	})
}

// githubQuietState is one centered confirmation on the panel's paper: a
// hairline ring, the state in one line, and the repo/branch that earned it.
func (a *App) githubQuietState() {
	c := ui.Current()
	t := c.Theme()
	hint := sel(a, func() string {
		return a.githubRepoLabel() + " · " + a.githubBranchLabel() + i18n.T(" pushed", " 已推送")
	})
	ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8), s.Padding(0, jui.Space24)).Children(func() {
		ui.Box().Style(s.Width(32), s.Height(32), s.Radius(jui.RadiusLG), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Icon(jui.IconCheck).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
		})
		ui.Text(i18n.T("No open pull requests", "当前没有打开的 Pull Request")).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(500), s.TextColor(s.Palette.
			Text))
		ui.Text(hint).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
	})
}

type githubPRKind int

const (
	githubPRCardShown githubPRKind = iota
	githubPRError
	githubPRNoBranch
	githubPRPushErr
	githubPRNotPushed
	githubPRNoneShown
)

func githubPRKindOf(a *App) githubPRKind {
	switch {
	case a.github.data.pr != nil:
		return githubPRCardShown
	case a.github.data.prErr != "":
		return githubPRError
	}
	switch {
	case a.githubBranchLabel() == "—":
		return githubPRNoBranch
	case a.github.data.pushErr != "":
		return githubPRPushErr
	case a.github.data.pushChecked && !a.github.data.branchPushed:
		return githubPRNotPushed
	}
	return githubPRNoneShown
}

func (a *App) githubPullRequestsView() {
	c := ui.Current()
	kind := sel(a, func() githubPRKind { return githubPRKindOf(a) })
	pr := sel(a, func() *model.PullRequest { return a.github.data.pr })
	prErr := sel(a, func() string { return a.github.data.prErr })
	pushErr := sel(a, func() string { return a.github.data.pushErr })
	branch := sel(a, func() string { return a.githubBranchLabel() })
	ui.Dynamic(func() {
		switch kind.Get() {
		case githubPRCardShown:
			if p := pr.Get(); p != nil {
				a.githubPRCard(p)
				a.githubChecksView(p)
			}
		case githubPRError:
			a.githubInlineError(i18n.T("Failed to read PRs", "读取 PR 失败"), prErr.Get())
		case githubPRNoBranch:
			a.githubEmpty(jui.IconGithub, i18n.T("This repository has no branches", "当前仓库没有分支"), i18n.T("Cannot look up PRs by branch on a detached HEAD.", "分离 HEAD 上无法按分支查找 PR。"))
		case githubPRPushErr:
			a.githubInlineError(i18n.T("Cannot tell whether the branch is pushed", "无法确认分支是否已推送"), pushErr.Get())
		case githubPRNotPushed:
			b := branch.Get()
			a.githubEmptyWithAction(jui.IconGithub, i18n.T("Branch not pushed yet", "分支尚未推送"), i18n.T("Refresh after pushing:", "推送后再刷新："),
				"git push -u origin "+b, i18n.T("Copy command", "复制命令"), func() {
					c.WriteClipboard("git push -u origin " + b)
					c.Toast(i18n.T("Push command copied", "已复制推送命令"))
				})
		default:
			a.githubEmptyWithAction(jui.IconGithub, i18n.T("No PR for the current branch", "当前分支没有 PR"), i18n.T("Branch pushed, but no PR yet.", "分支已推送，但还没有 PR。"),
				"", i18n.T("Open branch on GitHub", "在 GitHub 打开分支"), func() {
					a.openGitHubURL(a.githubBranchURL())
				})
		}
	})
}

func (a *App) githubPRCard(pr *model.PullRequest) {
	c := ui.Current()
	ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space12, 0, jui.Space12)).Children(func() {
		card := ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space12), s.Gap(jui.Space8), s.Radius(jui.RadiusSM), s.Background(s.Palette.
			Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.
			Border))
		card.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconBranch).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
				ui.Text(pr.HeadRefName).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				githubPill(githubPRPill(pr), func() s.Color { return githubPRPillColor(ui.Current().Theme(), pr) })
			})
			ui.Text(pr.Title).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.Width(s.Fill), s.LineHeight(1.35))
			meta := "#" + strconv.Itoa(pr.Number)
			if pr.Author != "" {
				meta += " · " + pr.Author
			}
			if age := githubRelativeTime(pr.UpdatedAt, time.Now()); age != "" {
				meta += " · " + age
			}
			ui.Text(meta).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			a.githubCheckSummaryRow()
			ui.Row().Style(s.Gap(jui.Space8), s.Wrap(true)).Children(func() {
				actionButton(actionPrimary, i18n.T("Open on GitHub", "在 GitHub 打开"), "open pull request in browser",
					i18n.T("Open in the default browser", "在默认浏览器中打开"), false, func() {
						a.openGitHubURL(pr.URL)
					}).Style(s.Height(26))
				branch := pr.HeadRefName
				actionButton(actionNeutral, i18n.T("Copy branch", "复制分支"), "copy pull request branch",
					i18n.T("Copy branch name", "复制分支名"), false, func() {
						c.WriteClipboard(branch)
						c.Toast(i18n.T("Branch copied", "已复制分支"))
					}).Style(s.Height(26), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
			})
		})
	})
}

func githubPRPillColor(t *ui.Theme, pr *model.PullRequest) s.Color {
	if pr == nil || pr.IsDraft {
		return t.TextMuted
	}
	switch strings.ToUpper(pr.State) {
	case "OPEN":
		return t.Success
	case "MERGED":
		return t.Accent
	case "CLOSED":
		return t.Danger
	}
	return t.TextMuted
}

func githubPill(text string, color func() s.Color) {
	if text == "" {
		return
	}
	ui.Text(text).Style(s.FontSize(textSize(textInterface, -2)), s.FontWeight(600), s.TextColor(color), s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusPill), s.Background(func() s.Color { return color().Alpha(0.12) }), s.NoShrink(true))
}

func (a *App) githubCheckSummaryRow() {
	checks := selFunc(a, func() []model.Check { return a.githubChecks() }, slices.Equal)
	ui.Dynamic(func() {
		cs := checks.Get()
		passed, failed, pending := 0, 0, 0
		for _, check := range cs {
			switch check.Bucket {
			case "pass", "skipping":
				passed++
			case "fail", "cancel":
				failed++
			default:
				pending++
			}
		}
		glyph, color := jui.IconClock, s.Palette.Warning
		switch {
		case len(cs) == 0:
			glyph, color = jui.IconDot, s.Palette.TextMuted
		case failed > 0:
			glyph, color = jui.IconAlert, s.Palette.Danger
		case pending > 0:
			glyph, color = jui.IconClock, s.Palette.Warning
		default:
			glyph, color = jui.IconCheck, s.Palette.Success
		}
		row := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(24), s.Padding(0, 0), s.Gap(jui.Space8),
			s.Hover(s.Background(s.Palette.SurfaceHover))).Label("toggle github checks").
			Tooltip(i18n.T("Expand or collapse checks", "展开或收起 checks")).Children(func() {
			ui.Icon(glyph).Style(s.FontSize(12), s.TextColor(color))
			ui.Text(githubCheckSummary(cs)).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(color))
			ui.Show(func() bool { return githubCheckNames(cs) != "" }, func() {
				ui.Text(githubCheckNames(cs)).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
			}, func() {
				ui.Spacer()
			})
			ui.Icon(jui.IconChevronDown).Style(s.FontSize(9), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		})
		row.OnClick(func() {
			a.github.checksOpen = !a.github.checksOpen
			a.publishUI()
		})
	})
}

func (a *App) githubChecksView(pr *model.PullRequest) {
	open := sel(a, func() bool { return a.github.checksOpen })
	checks := selFunc(a, func() []model.Check { return a.githubChecks() }, slices.Equal)
	checksErr := sel(a, func() string { return a.github.data.checksErr })
	ui.Show(open, func() {
		ui.Dynamic(func() {
			cs := checks.Get()
			passed, failed, pending := 0, 0, 0
			for _, check := range cs {
				switch check.Bucket {
				case "pass", "skipping":
					passed++
				case "fail", "cancel":
					failed++
				default:
					pending++
				}
			}
			ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space12, jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Text("Checks").Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
				ui.Text(strconv.Itoa(len(cs))).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.Padding(0, jui.Space4), s.Radius(jui.RadiusPill), s.Background(s.Palette.
					SurfaceHover))
				ui.Spacer()
				switch {
				case len(cs) == 0:
					ui.Text(i18n.T("No checks", "没有 checks")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
				case failed > 0:
					ui.Text(strconv.Itoa(failed)+i18n.T(" failed", " 个失败")).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(s.Palette.Danger))
				case pending > 0:
					ui.Text(strconv.Itoa(pending)+i18n.T(" in progress", " 个进行中")).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(s.Palette.Warning))
				default:
					ui.Text(i18n.T("All passing", "全部通过")).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(s.Palette.Success))
				}
			})
			if len(cs) == 0 {
				if errText := checksErr.Get(); errText != "" {
					a.githubInlineError(i18n.T("Failed to read checks", "读取 checks 失败"), errText)
				}
				return
			}
			for _, check := range cs {
				a.githubCheckRow(check)
			}
		})
	})
}

func (a *App) githubCheckRow(check model.Check) {
	glyph, color := jui.IconCheck, s.Palette.Success
	switch check.Bucket {
	case "fail", "cancel":
		glyph, color = jui.IconAlert, s.Palette.Danger
	case "pending":
		glyph, color = jui.IconClock, s.Palette.Warning
	case "skipping":
		glyph, color = jui.IconMinus, s.Palette.TextMuted
	}
	row := ui.ButtonBase().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(jui.Space8, jui.Space12), s.Gap(jui.Space8), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0), s.Hover(s.Background(s.Palette.SurfaceHover))).
		Label("github check " + check.Name).
		Tooltip(check.Link).Children(func() {
		ui.Icon(glyph).Style(s.FontSize(14), s.TextColor(color), s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
			ui.Text(check.Name).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
			sub := check.Event
			if sub == "" {
				sub = "check"
			}
			if check.Branch != "" {
				sub += " · " + check.Branch
			}
			ui.Text(sub).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
		ui.Text(githubCheckStatus(check)).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(color), s.NoShrink(true))
	})
	row.OnClick(func() {
		if check.Link != "" {
			a.openGitHubURL(check.Link)
		}
	})
}

func (a *App) githubActionsView() {
	runsErr := sel(a, func() string { return a.github.data.runsErr })
	runs := selFunc(a, func() []model.WorkflowRun { return a.github.data.runs }, slices.Equal)
	ui.Dynamic(func() {
		if errText := runsErr.Get(); errText != "" {
			a.githubInlineError(i18n.T("Failed to read Actions", "读取 Actions 失败"), errText)
			return
		}
		rs := runs.Get()
		if len(rs) > 8 {
			rs = rs[:8]
		}
		if len(rs) == 0 {
			a.githubEmpty(jui.IconPlay, i18n.T("No recent Actions runs", "没有最近的 Actions 运行"), i18n.T("This repository has no runs to show yet.", "这个仓库还没有可显示的运行记录。"))
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space12, jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Text("Actions").Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
			ui.Text(strconv.Itoa(len(rs))).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.Padding(0, jui.Space4), s.Radius(jui.RadiusPill), s.Background(s.Palette.
				SurfaceHover))
		})
		for _, run := range rs {
			a.githubRunRow(run)
		}
	})
}

func (a *App) githubRunRow(run model.WorkflowRun) {
	glyph, color := jui.IconPlay, s.Palette.TextMuted
	switch githubRunStatus(run) {
	case i18n.T("Success", "成功"):
		glyph, color = jui.IconCheck, s.Palette.Success
	case i18n.T("Failed", "失败"):
		glyph, color = jui.IconAlert, s.Palette.Danger
	case i18n.T("In progress", "进行中"), i18n.T("Waiting", "等待中"):
		glyph, color = jui.IconClock, s.Palette.Warning
	}
	row := ui.ButtonBase().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(jui.Space8, jui.Space12), s.Gap(jui.Space8), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0), s.Hover(s.Background(s.Palette.SurfaceHover))).Label("github run " + run.Name).
		Tooltip(run.URL).Children(func() {
		ui.Icon(glyph).Style(s.FontSize(13), s.TextColor(color), s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
			ui.Text(run.Name).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
			title := run.DisplayTitle
			if title == "" {
				title = run.Branch
			}
			sub := title
			if run.Branch != "" && run.Branch != title {
				sub += " · " + run.Branch
			}
			if age := githubRelativeTime(run.CreatedAt, time.Now()); age != "" {
				sub += " · " + age
			}
			ui.Text(sub).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
		ui.Text(githubRunStatus(run)).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(color), s.NoShrink(true))
	})
	row.OnClick(func() {
		a.openGitHubURL(run.URL)
	})
}

func githubIssuesEqual(a, b []model.Issue) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Number != b[i].Number || a[i].Title != b[i].Title || a[i].URL != b[i].URL ||
			a[i].Comments != b[i].Comments || !slices.Equal(a[i].Labels, b[i].Labels) {
			return false
		}
	}
	return true
}

func (a *App) githubIssuesView() {
	issuesErr := sel(a, func() string { return a.github.data.issuesErr })
	issues := selFunc(a, func() []model.Issue { return a.github.data.issues }, githubIssuesEqual)
	ui.Dynamic(func() {
		if errText := issuesErr.Get(); errText != "" {
			a.githubInlineError(i18n.T("Failed to read Issues", "读取 Issues 失败"), errText)
			return
		}
		is := issues.Get()
		if len(is) > 10 {
			is = is[:10]
		}
		if len(is) == 0 {
			a.githubEmpty(jui.IconIssue, i18n.T("No open issues", "没有打开的 Issues"), i18n.T("This repository has no open issues right now.", "这个仓库目前没有 open issue。"))
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space12, jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Text("Issues").Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
			ui.Text(strconv.Itoa(len(is))).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.Padding(0, jui.Space4), s.Radius(jui.RadiusPill), s.Background(s.Palette.
				SurfaceHover))
		})
		for _, issue := range is {
			a.githubIssueRow(issue)
		}
	})
}

func (a *App) githubIssueRow(issue model.Issue) {
	row := ui.ButtonBase().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(jui.Space8, jui.Space12), s.Gap(jui.Space8), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0), s.Hover(s.Background(s.Palette.SurfaceHover))).Label("github issue " + strconv.Itoa(issue.Number)).
		Tooltip(issue.URL).Children(func() {
		ui.Icon(jui.IconIssue).Style(s.FontSize(13), s.TextColor(s.Palette.Success), s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.Space4)).Children(func() {
			ui.Text("#"+strconv.Itoa(issue.Number)+"  "+issue.Title).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(500), s.TextColor(s.Palette.
				Text), s.SingleLine(true))
			if len(issue.Labels) > 0 {
				ui.Row().Style(s.Gap(jui.Space4), s.Wrap(true)).Children(func() {
					for i, label := range issue.Labels {
						if i == githubIssueLabelLimit {
							break
						}
						githubLabelChip(label)
					}
				})
			}
		})
		if issue.Comments > 0 {
			ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Icon(jui.IconComment).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
				ui.Text(strconv.Itoa(issue.Comments)).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted))
			})
		}
	})
	row.OnClick(func() {
		a.openGitHubURL(issue.URL)
	})
}

func githubLabelChip(label string) {
	ui.Text(label).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.Padding(0, jui.Space4), s.Radius(jui.RadiusPill), s.Background(s.Palette.
		SurfaceHover), s.BorderWidth(0.5), s.BorderColor(s.Palette.
		Border), s.SingleLine(true))
}

func (a *App) githubMissingState() {
	errText := sel(a, func() string {
		if a.github.ghErr != "" {
			return a.github.ghErr
		}
		return a.github.data.ghErr
	})
	remoteHost := sel(a, func() string { return strings.TrimSpace(a.github.data.remoteHost) })
	ui.Dynamic(func() {
		err := errText.Peek()
		host := remoteHost.Get()
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Padding(jui.Space16, jui.Space12), s.Gap(jui.Space8)).Children(func() {
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconAlert).Style(s.FontSize(14), s.TextColor(s.Palette.Warning))
				ui.Text(i18n.T("gh not found", "未找到 gh")).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text))
			})
			if err != "" {
				ui.Text(err).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill)).Selectable()
			}
			if host != "" {
				ui.Text(i18n.T("On ", "在 ")+host+i18n.T(" install GitHub CLI and make sure gh is on the PATH, then refresh.", " 上安装 GitHub CLI 并让 gh 出现在 PATH 中，然后刷新。")).
					Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
				actionButton(actionNeutral, i18n.T("Retry", "重试"), "retry github", i18n.T("Reload gh on the host", "重新读取主机上的 gh"),
					false, a.refreshGitHub).Style(s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
				return
			}
			ui.Text(i18n.T("Install the GitHub CLI, or set the gh path in Settings.", "安装 GitHub CLI，或在设置里指定 gh 路径。")).
				Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
			ui.Row().Style(s.Gap(jui.Space8)).Children(func() {
				actionButton(actionPrimary, i18n.T("Open Settings", "打开设置"), "open settings from github missing",
					i18n.T("Set gh path", "设置 gh 路径"), false, a.openSettings)
				actionButton(actionNeutral, i18n.T("Retry", "重试"), "retry github", i18n.T("Re-detect gh", "重新检测 gh"), false, a.refreshGitHub).
					Style(s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
			})
		})
	})
}

func (a *App) githubLoginState() {
	c := ui.Current()
	remoteHost := sel(a, func() string { return strings.TrimSpace(a.github.data.remoteHost) })
	errText := sel(a, func() string { return a.github.data.errText })
	ui.Dynamic(func() {
		host := remoteHost.Get()
		err := errText.Peek()
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Padding(jui.Space16, jui.Space12), s.Gap(jui.Space8)).Children(func() {
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconGithub).Style(s.FontSize(14), s.TextColor(s.Palette.Warning))
				ui.Text(i18n.T("gh is not signed in", "gh 未登录")).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text))
			})
			hint := i18n.T("Run the command below to sign in to GitHub, then refresh:", "运行以下命令登录 GitHub，然后刷新：")
			if host != "" {
				hint = i18n.T("On ", "在 ") + host + i18n.T(" run the command below to sign in to GitHub, then refresh:", " 上运行以下命令登录 GitHub，然后刷新：")
			}
			ui.Text(hint).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
			ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, jui.Space4, 0, jui.Space8), s.Gap(jui.Space8), s.Radius(jui.RadiusSM), s.Background(s.Palette.
				Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.
				Border), s.Align(s.Center)).
				Children(func() {
					ui.Text("gh auth login").Style(s.Font("monospace"), s.FontSize(textSize(textCode, 0)), s.TextColor(s.Palette.Text), s.Grow(1)).Selectable()
					jui.IconButton(jui.IconClipboard, "copy github login command", i18n.T("Copy command", "复制命令"), false, func() {
						c.WriteClipboard("gh auth login")
						c.Toast(i18n.T("Login command copied", "已复制登录命令"))
					})
				})
			if err != "" {
				ui.Text(err).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(s.Palette.
					TextMuted), s.Width(s.Fill)).Selectable()
			}
			ui.Row().Style(s.Gap(jui.Space8)).Children(func() {
				actionButton(actionPrimary, i18n.T("Sign in and refresh", "登录后刷新"), "refresh github after login",
					i18n.T("Reload GitHub", "重新读取 GitHub"), false, a.refreshGitHub)
				if host == "" {
					actionButton(actionNeutral, i18n.T("Open Settings", "打开设置"), "open settings from github login",
						i18n.T("Set gh path", "设置 gh 路径"), false, a.openSettings).Style(s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
				}
			})
		})
	})
}

// githubDisabledState is the one body a host-bound GitHub tab draws when the
// host cannot serve it: an older interface, or a host without the domain.
func (a *App) githubDisabledState(title, hint string) {
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Padding(jui.Space16, jui.Space12), s.Gap(jui.Space8)).Children(func() {
		ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Icon(jui.IconGithub).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
			ui.Text(title).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(s.Palette.Text))
		})
		if hint != "" {
			ui.Text(hint).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
		}
	})
}

func (a *App) githubOfflineState() {
	hostLabel := sel(a, func() string { return a.remoteGitHubHostLabel() })
	ui.Dynamic(func() {
		host := hostLabel.Get()
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Padding(jui.Space16, jui.Space12), s.Gap(jui.Space8)).Children(func() {
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconGithub).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
				ui.Text(i18n.T("Host offline", "主机离线")).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text))
			})
			ui.Text(host+i18n.T("'s connection dropped. GitHub reloads automatically once it reconnects.", " 的连接已断开。重新连接后会自动读取 GitHub。")).
				Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
		})
	})
}

func (a *App) githubNoReposState() {
	remote := sel(a, func() bool {
		return a.github.remote.known || a.github.data.remoteHost != "" || a.remoteGitHubActive()
	})
	hostLabel := sel(a, func() string { return a.remoteGitHubHostLabel() })
	title := sel(a, func() string {
		if a.github.reposErr != "" {
			// A failed discovery is not an empty project.
			return i18n.T("Failed to read host repositories", "读取主机仓库失败")
		}
		return i18n.T("No host repositories found", "没有找到主机仓库")
	})
	reposLoading := sel(a, func() bool { return a.github.reposLoading })
	reposErr := sel(a, func() string { return a.github.reposErr })
	root := sel(a, func() string { return a.githubReposDir() })
	ui.Dynamic(func() {
		if remote.Get() {
			host := hostLabel.Get()
			err := reposErr.Get()
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Padding(jui.Space16, jui.Space12), s.Gap(jui.Space8)).Children(func() {
				ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					ui.Icon(jui.IconRepo).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
					ui.Text(title.Peek()).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text))
				})
				if reposLoading.Peek() {
					ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
						a.spinner("github-empty-repos", s.Palette.TextMuted)
						ui.Text(i18n.T("Reading host repositories…", "正在读取主机仓库…")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
					})
				}
				if err != "" {
					ui.Text(err).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(s.Palette.
						Danger), s.Width(s.Fill)).Selectable()
					ui.Text(i18n.T("Check ", "检查 ")+host+i18n.T("'s connection and try again.", " 的连接后重试。")).
						Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
				} else {
					ui.Text(host+i18n.T("'s projects contain no Git repositories.", " 的项目中没有发现 Git 仓库。")).
						Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
				}
				actionButton(actionPrimary, i18n.T("Refresh", "刷新"), "refresh github repos", i18n.T("Reload host repositories", "重新读取主机仓库"),
					false, a.refreshGitHub)
			})
			return
		}
		err := reposErr.Get()
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Padding(jui.Space16, jui.Space12), s.Gap(jui.Space8)).Children(func() {
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconRepo).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
				ui.Text(i18n.T("No local repositories found", "没有找到本地仓库")).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text))
			})
			if reposLoading.Peek() {
				ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					a.spinner("github-empty-repos", s.Palette.TextMuted)
					ui.Text(i18n.T("Scanning repositories…", "正在扫描仓库…")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
				})
			}
			if err != "" {
				ui.Text(err).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(s.Palette.
					Danger), s.Width(s.Fill)).Selectable()
			}
			ui.Text(i18n.T("Repositories folder:", "仓库文件夹：")+root.Peek()).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(s.Palette.
				TextMuted), s.Width(s.Fill)).Selectable()
			ui.Text(i18n.T("Put repositories containing .git in this folder, or pick a local project.", "把包含 .git 的仓库放在这个文件夹下，或选择一个本地项目。")).
				Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
			ui.Row().Style(s.Gap(jui.Space8)).Children(func() {
				actionButton(actionPrimary, i18n.T("Refresh", "刷新"), "refresh github repos", i18n.T("Rescan repositories", "重新扫描仓库"),
					false, a.refreshGitHub)
				actionButton(actionNeutral, i18n.T("Open Settings", "打开设置"), "open settings from github repos",
					i18n.T("Change repositories folder", "修改仓库文件夹"), false, a.openSettings).Style(s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
			})
		})
	})
}

func (a *App) githubNoRemoteState() {
	path := sel(a, func() string { return a.github.selected.Path })
	host := sel(a, func() string { return strings.TrimSpace(a.github.data.remoteHost) })
	ui.Dynamic(func() {
		h := host.Get()
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Padding(jui.Space16, jui.Space12), s.Gap(jui.Space8)).Children(func() {
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconRepo).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
				ui.Text(i18n.T("No GitHub remote", "没有 GitHub remote")).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text))
			})
			ui.Text(path.Peek()).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(s.Palette.
				TextMuted), s.Width(s.Fill)).Selectable()
			hint := i18n.T("This repository has no origin, or origin is not github.com.", "这个仓库没有 origin，或 origin 不是 github.com。")
			if h != "" {
				hint = h + i18n.T(" repositories have no origin, or origin is not github.com.", " 上的仓库没有 origin，或 origin 不是 github.com。")
			}
			ui.Text(hint).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
			ui.Row().Style(s.Gap(jui.Space8)).Children(func() {
				actionButton(actionNeutral, i18n.T("Choose a repository", "选择仓库"), "choose another github repo",
					i18n.T("Open the repository switcher", "打开仓库切换器"), false, func() {
						a.github.repoOpen = true
						a.publishUI()
					}).Style(s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
				actionButton(actionNeutral, i18n.T("Refresh", "刷新"), "refresh github no remote",
					i18n.T("Rescan repositories", "重新扫描仓库"), false, a.refreshGitHub).Style(s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
			})
		})
	})
}

func (a *App) githubErrorState() {
	host := sel(a, func() string { return strings.TrimSpace(a.github.data.remoteHost) })
	errText := sel(a, func() string { return a.github.data.errText })
	ui.Dynamic(func() {
		h := host.Get()
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Padding(jui.Space16, jui.Space12), s.Gap(jui.Space8)).Children(func() {
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconAlert).Style(s.FontSize(14), s.TextColor(s.Palette.Danger))
				ui.Text(i18n.T("Failed to read GitHub", "读取 GitHub 失败")).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text))
			})
			if h != "" {
				ui.Text(i18n.T("On ", "在 ")+h+i18n.T(" read failed.", " 上读取失败。")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
			}
			ui.Text(errText.Peek()).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(s.Palette.
				TextMuted), s.Width(s.Fill)).Selectable()
			actionButton(actionNeutral, i18n.T("Retry", "重试"), "retry github error", i18n.T("Reload", "重新读取"),
				false, a.refreshGitHub).Style(s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
		})
	})
}

func (a *App) githubInlineError(title, text string) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space12, 0, jui.Space12)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space12), s.Gap(jui.Space4), s.Radius(jui.RadiusSM), s.Background(s.Palette.
			Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.
			Border)).Children(func() {
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
				ui.Text(title).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.Danger))
			})
			ui.Text(text).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill)).Selectable()
		})
	})
}

func (a *App) githubEmpty(glyph *ui.SVG, title, hint string) {
	a.githubEmptyWithAction(glyph, title, hint, "", "", nil)
}

func (a *App) githubEmptyWithAction(glyph *ui.SVG, title, hint, code, action string, fn func()) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space12, 0, jui.Space12)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space12), s.Gap(jui.Space4), s.Radius(jui.RadiusSM), s.Background(s.Palette.
			Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.
			Border)).Children(func() {
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(glyph).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
				ui.Text(title).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
			})
			if hint != "" {
				ui.Text(hint).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill))
			}
			if code != "" {
				ui.Text(code).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.Text), s.Width(s.Fill)).Selectable()
			}
			if action != "" && fn != nil {
				actionButton(actionNeutral, action, "github empty action "+action,
					action, false, fn).Style(s.Height(26), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
			}
		})
	})
}

func (a *App) githubAllReposView() {
	remoteKnown := sel(a, func() bool { return a.github.remote.known })
	selectedPath := sel(a, func() string { return a.github.selected.Path })
	filtered := selFunc(a, func() []model.Repo { return a.githubFilteredRepos() }, slices.Equal)
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
		a.githubAllReposHeader()
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Label("github all repos").Children(func() {
			ui.Dynamic(func() {
				fs := filtered.Get()
				selPath := selectedPath.Get()
				ui.Column().Style(s.Width(s.Fill)).Children(func() {
					if remoteKnown.Peek() {
						// Host repositories carry no per-repo remote until read,
						// so the GitHub/local split would be a guess.
						a.githubRepoGroup(i18n.T("Host repositories", "主机仓库"), jui.IconRepo, fs, selPath, a.selectGitHubRepo)
						if len(fs) == 0 {
							ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space16, jui.Space12), s.Gap(jui.Space4)).Children(func() {
								ui.Text(i18n.T("No matching repositories", "没有匹配的仓库")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text))
								ui.Text(i18n.T("Change the search, or refresh host repositories.", "修改搜索，或刷新主机仓库。")).
									Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
							})
						}
						return
					}
					remote, local := model.GroupRepos(fs)
					a.githubRepoGroup("GitHub", jui.IconGithub, remote, selPath, a.selectGitHubRepo)
					a.githubRepoGroup(i18n.T("Local only", "仅本地"), jui.IconRepo, local, selPath, a.selectGitHubRepo)
					if len(remote) == 0 && len(local) == 0 {
						ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space16, jui.Space12), s.Gap(jui.Space4)).Children(func() {
							ui.Text(i18n.T("No matching repositories", "没有匹配的仓库")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text))
							ui.Text(i18n.T("Change the search, or refresh the repository list.", "修改搜索，或刷新仓库列表。")).
								Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
						})
					}
				})
			})
		})
		ui.Show(sel(a, func() bool { return a.github.reposLoading }), func() {
			ui.Row().Style(s.NoShrink(true), s.Padding(jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				a.spinner("github-all-repos", s.Palette.TextMuted)
				ui.Text(sel(a, func() string { return a.githubReposLoadingText() })).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted))
			})
		})
		ui.Show(sel(a, func() bool { return a.github.reposErr != "" }), func() {
			ui.Text(sel(a, func() string { return a.github.reposErr })).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.Padding(0, jui.Space12, jui.Space8, jui.Space12)).Tooltip(a.github.reposErr)
		})
	})
}

func (a *App) githubAllReposHeader() {
	query := a.bindString(&a.github.repoQuery)
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Height(64), s.Padding(jui.Space4, jui.Space12), s.Gap(jui.Space4), s.Justify(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			jui.IconButton(jui.IconArrowLeft, "github all repos back", i18n.T("Back to current repository", "返回当前仓库"), false, func() {
				a.github.allRepos = false
				a.github.repoQuery = ""
				a.publishUI()
			})
			ui.Text(i18n.T("All repositories", "全部仓库")).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.Grow(1))
			ui.Show(sel(a, func() bool { return a.github.reposLoading }), func() {
				a.spinner("github-all-header", s.Palette.TextMuted)
			})
			jui.IconButton(jui.IconRefresh, "refresh github all repos", i18n.T("Refresh all repositories", "刷新全部仓库"), false, func() {
				a.refreshGitHub()
				a.publishUI()
			})
		})
		ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, jui.Space8), s.Gap(jui.Space8), s.Radius(jui.RadiusSM), s.Background(s.Palette.
			Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.
			Border), s.Align(s.Center)).Children(func() {
			ui.Icon(jui.IconSearch).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			in := ui.TextInput(query).
				Placeholder(i18n.T("Search repositories…", "搜索仓库…")).Label("github all repos search")
			in.Style(s.FontSize(textSize(textInterface, 0)), s.MinWidth(0), s.Grow(1))
			in.OnChange(func() {
				a.github.repoQuery = query.Peek()
				a.publishUI()
			})
		})
	})
}

func (a *App) githubRepoGroup(title string, glyph *ui.SVG, repos []model.Repo, selectedPath string, choose func(string)) {
	if len(repos) == 0 {
		return
	}

	ui.Column().Style(s.Width(s.Fill)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space12, jui.Space4, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Icon(glyph).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			ui.Text(title).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
			ui.Text(strconv.Itoa(len(repos))).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.Padding(0, jui.Space4), s.Radius(jui.RadiusPill), s.Background(s.Palette.
				SurfaceHover))
		})
		ui.For(repos, func(repo model.Repo) string { return repo.Path }, func(repo model.Repo) {
			selected := sel(a, func() bool { return samePath(repo.Path, a.github.selected.Path) })
			row := ui.ButtonBase().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(38), s.Padding(0, jui.Space12), s.Gap(jui.Space8),
				s.When(selected, s.Background(s.Palette.Accent.Alpha(0.10))),
				s.When(func() bool { return !selected.Get() }, s.Hover(s.Background(s.Palette.SurfaceHover)))).
				Label("github all repo " + repo.Path).Tooltip(repo.Path).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
					ui.Icon(jui.IconRepo).Style(s.FontSize(12), s.Dynamic(func() s.Attr {
						if selected.Get() {
							return s.TextColor(s.Palette.Accent)
						}
						return s.TextColor(s.Palette.TextMuted)
					}))
					ui.Text(repo.Name).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true))
					ui.Text(a.githubRepoSubtitleText(repo)).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.
						TextMuted), s.SingleLine(true))
				})
				ui.Show(selected, func() {
					ui.Icon(jui.IconCheck).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
				}, func() {
					status := "GitHub"
					if repo.Remote.String() == "" {
						status = i18n.T("Local only", "仅本地")
						if repo.HasRemote {
							status = i18n.T("Non-GitHub", "非 GitHub")
						}
					}
					ui.Text(status).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				})
			})
			row.OnClick(func() {
				choose(repo.Path)
				a.publishUI()
			})
		})
	})
}
