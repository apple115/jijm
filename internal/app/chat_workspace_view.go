package app

import (
	"path/filepath"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	"jijm/internal/model"
	jui "jijm/internal/ui"
)

// workspaceSelectable reports whether the active chat can bind a workspace:
// user chats in a loaded project can, bot chats and projectless chats cannot.
func (a *App) workspaceSelectable() bool {
	c := a.active()
	if c == nil || ChatRoleOf(c.meta) == ChatRoleBot || strings.TrimSpace(c.meta.ProjectID) == "" {
		return false
	}
	_, ok := a.projectByID(c.meta.ProjectID)
	return ok
}

// setWorkspaceOpen keeps the field and the popover's bridged signal in step.
// The popover is dismissed by mygo itself, so the bridge is the only way both
// sides learn about a click outside or Escape.
func (a *App) setWorkspaceOpen(open bool) {
	a.workspace.open = open
	if !open {
		a.workspace.page = workspacePageBranches
		a.workspace.newBranch = ""
		a.workspace.err = ""
	}
	if b, ok := a.binds.bools[&a.workspace.open]; ok {
		b.sig.Set(open)
		b.last = open
	}
}

func (a *App) setWorkspaceNewBranch(value string) {
	a.workspace.newBranch = value
	if b, ok := a.binds.strings[&a.workspace.newBranch]; ok {
		b.sig.Set(value)
		b.last = value
	}
}

func (a *App) toggleWorkspaceMenu() {
	if a.workspace.open {
		a.setWorkspaceOpen(false)
		a.publishUI()
		return
	}
	if !a.workspaceSelectable() {
		return
	}
	a.setWorkspaceOpen(true)
	a.workspace.page = workspacePageBranches
	if !a.workspaceGitReady() {
		a.loadGit()
	}
	a.publishUI()
}

// chatGitToggle is the composer's quiet workspace status: the chat's
// workspace breadcrumb (repo / worktree / branch) with the branch and change
// summary. It opens the lightweight workspace picker; it sits with no fill or
// border in the status line above the composer, and only gains a surface on
// hover.
func (a *App) chatGitToggle() {
	summary := sel(a, a.chatGitSummary)
	canPick := a.workspaceSelectable()

	chip := ui.Row().Label("chat workspace chip").Style(s.AlignSelf(s.Start), s.Height(24), s.NoShrink(true), s.MinWidth(0), s.Align(s.Center)).Children(func() {
		// The 8px inset matches the composer's own padding, so the branch glyph
		// starts on the same vertical guide as the placeholder below it.
		trigger := ui.ButtonBase().KeepFocus().Label("chat workspace trigger").Tooltip(i18n.T("Repository, worktree and branch", "切换仓库、工作树与分支")).Disabled(!canPick).
			Style(s.Height(24), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space4), s.Align(s.Center), s.MinWidth(0), s.Background(s.Transparent),
				s.When(canPick, s.Hover(s.Background(s.Palette.SurfaceHover)))).
			Children(func() {
				ui.DynamicOn(summary.Get, func(v chatGitSummary) {
					ui.Icon(jui.IconBranch).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					repo := v.repo
					if repo == "" {
						repo = v.name
					}
					monoMuted := s.Of(s.Font("monospace"), s.FontSize(10), s.TextColor(s.Palette.TextMuted))
					monoStrong := s.Of(s.Font("monospace"), s.FontSize(10), s.TextColor(s.Palette.Text), s.FontWeight(500))
					monoAdd := s.Of(s.Font("monospace"), s.FontSize(10), s.TextColor(s.Palette.Success))
					monoDel := s.Of(s.Font("monospace"), s.FontSize(10), s.TextColor(s.Palette.Danger))
					plain := s.Of(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
					// One Spans for the whole summary keeps the breadcrumb, the
					// git counts and "N files" on one text baseline even though
					// they mix mono, sans and colour; separate Text nodes centre
					// by line box and read as slightly raised.
					spans := make([]ui.Span, 0, 14)
					push := func(text string, style s.Attr) {
						spans = append(spans, ui.Span{Text: text, Style: style})
					}
					shown := false
					if repo != "" {
						push(repo, monoMuted)
						shown = true
					}
					if v.worktree != "" {
						if shown {
							push(" / ", monoMuted)
						}
						push(v.worktree, monoMuted)
						shown = true
					}
					if v.branch != "" {
						if shown {
							push(" / ", monoMuted)
						}
						push(v.branch, monoStrong)
						shown = true
					}
					if !shown {
						push(v.name, monoStrong)
					}
					tip := strings.TrimSpace(strings.Join([]string{repo, v.worktree, v.branch}, " / "))
					tip = strings.Trim(tip, "/ ")
					if v.tip != "" {
						tip += "\n" + v.tip
					}
					if v.warning != "" {
						push(" ⚠ "+v.warning, s.Of(s.FontSize(10), s.TextColor(s.Palette.Danger)))
					}
					if v.added != "" {
						push(" +"+v.added, monoAdd)
					}
					if v.removed != "" {
						push(" −"+v.removed, monoDel)
					}
					if v.files > 0 {
						label := i18n.Tf("%d files", "%d 文件", v.files)
						if v.files == 1 {
							label = i18n.T("1 file", "1 文件")
						}
						push(" "+label, plain)
					}
					ui.Spans(spans).Style(s.SingleLine(true), s.MinWidth(0), s.Shrink(1), s.MaxWidth(272)).Tooltip(tip)
					if canPick {
						ui.Icon(jui.IconChevronDown).Style(s.FontSize(8), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					}
				})
			})
		trigger.OnClick(a.toggleWorkspaceMenu)
	})

	bindOpen := a.bindBool(&a.workspace.open)
	ui.PopoverBase(chip, bindOpen, func(panel ui.Element) {
		a.chatWorkspacePopover(panel)
	}, ui.Placement{Side: ui.SideTop, Align: s.Start, Offset: 8})
}

// chatToolsToggle is the Git action beside Terminal in the composer's status
// line. It always opens the tools card on Git, replacing whatever tab is
// already showing instead of closing the card; the card's own X closes it.
// The glyph turns from muted to ink while Git is the visible tab.
func (a *App) chatToolsToggle() {
	gitOpen := sel(a, func() bool { return a.chatToolsVisible() && a.inspector.tab == inspectorGit })
	b := ui.ButtonBase().KeepFocus().Label("chat git toggle").Tooltip(i18n.T("Git", "Git")).
		Style(s.Width(24), s.Height(24), s.Padding(0), s.NoShrink(true), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Justify(s.Center),
			s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover))).
		Children(func() {
			ui.DynamicOn(gitOpen.Get, func(visible bool) {
				color := s.Palette.TextMuted
				if visible {
					color = s.Palette.Text
				}
				ui.Icon(jui.IconGit).Style(s.FontSize(13), s.TextColor(color))
			})
		})
	b.OnClick(func() {
		a.setWorkspaceOpen(false)
		a.openChatTools(inspectorGit)
	})
}

type workspacePickerRow struct {
	label   string
	text    string
	icon    *ui.SVG
	active  bool
	tag     string
	tagMono bool
	tagGood bool
	plus    bool
	busy    bool
	onClick func()
}

func (a *App) workspacePickerRow(r workspacePickerRow) {
	b := ui.ButtonBase().KeepFocus().Label(r.label).Disabled(r.busy).
		Style(s.Width(s.Fill), s.Height(27), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center),
			s.When(r.active, s.Background(s.Palette.SurfaceHover)),
			s.When(!r.active, s.Hover(s.Background(s.Palette.SurfaceHover))),
			s.When(r.busy, s.Opacity(0.5))).
		Children(func() {
			if r.icon != nil {
				ui.Icon(r.icon).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			}
			ui.Text(r.text).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			if r.tag != "" {
				if r.tagGood {
					ui.Text(r.tag).Style(s.FontSize(9.5), s.TextColor(s.Palette.Success), s.Background(s.Palette.Success.Alpha(0.12)), s.Padding(jui.SpaceTight, jui.Space4), s.Radius(jui.RadiusXS), s.SingleLine(true), s.NoShrink(true))
				} else if r.tagMono {
					ui.Text(r.tag).Style(s.Font("monospace"), s.FontSize(9.5), s.TextColor(s.Palette.TextMuted), s.Background(s.Palette.SurfaceHover), s.Padding(jui.SpaceTight, jui.Space4), s.Radius(jui.RadiusXS), s.SingleLine(true), s.NoShrink(true))
				} else {
					ui.Text(r.tag).Style(s.FontSize(9.5), s.TextColor(s.Palette.TextMuted), s.Background(s.Palette.SurfaceHover), s.Padding(jui.SpaceTight, jui.Space4), s.Radius(jui.RadiusXS), s.SingleLine(true), s.NoShrink(true))
				}
			}
			if r.active {
				ui.Icon(jui.IconCheck).Style(s.FontSize(11), s.TextColor(s.Palette.Success), s.NoShrink(true))
			}
		})
	b.OnClick(r.onClick)
}

func (a *App) workspacePickerPill(label, text string, icon *ui.SVG, active bool, onClick func()) {
	b := ui.ButtonBase().KeepFocus().Label(label).Tooltip(text).
		Style(s.Height(22), s.Padding(0, jui.Space4), s.Radius(jui.RadiusSM), s.Gap(jui.Space4), s.Align(s.Center), s.MinWidth(0), s.NoShrink(true),
			s.When(active, s.Background(s.Palette.SurfaceHover)),
			s.When(!active, s.Hover(s.Background(s.Palette.SurfaceHover)))).
		Children(func() {
			ui.Icon(icon).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(text).Style(s.Font("monospace"), s.FontSize(10), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MaxWidth(118), s.MinWidth(0), s.Shrink(1))
			ui.Icon(jui.IconChevronDown).Style(s.FontSize(8), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		})
	b.OnClick(onClick)
}

func (a *App) chatWorkspacePopover(panel ui.Element) {
	c := ui.Current()
	t := c.Theme()
	summary := sel(a, a.chatGitSummary)
	page := sel(a, func() workspaceMenuPage { return a.workspace.page })
	paths := selFunc(a, func() []string { return slices.Clone(a.workspaceRepoPaths()) }, slices.Equal)
	branches := selFunc(a, func() []model.Branch { return slices.Clone(a.git.data.Branches) }, slices.Equal)
	worktrees := selFunc(a, func() []model.Worktree { return slices.Clone(a.workspaceWorktrees()) }, slices.Equal)
	busy := sel(a, func() bool { return a.git.branchSwitching || a.git.write.busy })
	errText := sel(a, func() string { return a.workspace.err })
	loading := sel(a, func() bool { return a.git.loading || a.git.repositories.loading })

	panel.Style(jui.PopoverMotion(), s.Width(300), s.MaxWidth(300), s.Padding(jui.Space8), s.Radius(jui.RadiusMD),
		s.Background(jui.RaisedSurface(t)), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border), s.Shadow(s.BoxShadow{X: 0, Y: 6, Blur: 24, Spread: 0, Color: s.RGBA(27, 27, 24, 0.12)})).
		Label("chat workspace picker").Children(func() {
		ui.Dynamic(func() {
			sum := summary.Get()
			pg := page.Get()
			reps := paths.Get()
			brs := branches.Get()
			wts := worktrees.Get()
			busyNow := busy.Get()
			err := errText.Get()
			waiting := loading.Get()

			proj, hasProj := a.selectedProject()
			activeChat := a.active()
			repoPath, worktreePath := a.chatEffectiveWorkspace(activeChat)
			repoLabel := sum.repo
			if repoLabel == "" && hasProj {
				repoLabel = proj.Name
			}
			worktreeLabel := sum.worktree
			if worktreeLabel == "" {
				worktreeLabel = i18n.T("main worktree", "主工作树")
			}

			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 0, jui.Space8, 0), s.Gap(jui.SpaceTight), s.Align(s.Center)).Children(func() {
				a.workspacePickerPill("workspace repo pill", repoLabel, jui.IconRepo, pg == workspacePageRepos, func() {
					a.workspace.page = workspacePageRepos
					a.workspace.err = ""
					if !a.workspaceGitReady() {
						a.loadGit()
					}
					a.publishUI()
				})
				ui.Text("/").Style(s.FontSize(10), s.Font("monospace"), s.TextColor(s.Palette.TextMuted))
				a.workspacePickerPill("workspace worktree pill", worktreeLabel, jui.IconWorktree, pg == workspacePageWorktrees, func() {
					a.workspace.page = workspacePageWorktrees
					a.workspace.err = ""
					if !a.workspaceGitReady() {
						a.loadGit()
					}
					a.publishUI()
				})
			})

			if err != "" {
				ui.Text(err).Style(s.Width(s.Fill), s.Padding(jui.SpaceTight, jui.Space8, jui.Space4, jui.Space8), s.Font("monospace"), s.FontSize(10), s.TextColor(s.Palette.Danger))
			}

			ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(212), s.MinHeight(0)).ScrollbarStyle(jui.MenuScrollbar).Label("workspace options").Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight)).Children(func() {
					switch pg {
					case workspacePageRepos:
						rootOffered := false
						if hasProj && strings.TrimSpace(proj.Path) != "" && !containsSamePath(reps, proj.Path) {
							rootOffered = true
							a.workspacePickerRow(workspacePickerRow{
								label: "workspace repo root", text: proj.Name, icon: jui.IconRepo,
								active: samePath(repoPath, proj.Path), tag: i18n.T("root", "根目录"), busy: busyNow,
								onClick: func() {
									a.setActiveChatWorkspace(proj.Path, "")
									a.setWorkspaceOpen(false)
									a.publishUI()
								},
							})
						}
						_ = rootOffered
						for _, path := range reps {
							path := path
							a.workspacePickerRow(workspacePickerRow{
								label: "workspace repo " + path, text: workspaceRepoDisplayName(proj, path), icon: jui.IconGitRepo,
								active: samePath(repoPath, path), busy: busyNow,
								onClick: func() {
									a.setActiveChatWorkspace(path, "")
									a.setWorkspaceOpen(false)
									a.publishUI()
								},
							})
						}
						if len(reps) == 0 && !rootOffered {
							msg := i18n.T("No repositories found", "未找到仓库")
							if waiting {
								msg = i18n.T("Looking for repositories…", "正在查找仓库…")
							}
							ui.Text(msg).Style(s.Padding(jui.Space8, jui.Space8), s.FontSize(11), s.TextColor(s.Palette.TextMuted))
						}

					case workspacePageWorktrees:
						if repoPath == "" {
							ui.Text(i18n.T("Pick a repository first", "先选择仓库")).Style(s.Padding(jui.Space8, jui.Space8), s.FontSize(11), s.TextColor(s.Palette.TextMuted))
						} else {
							currentCwd := repoPath
							if worktreePath != "" {
								currentCwd = worktreePath
							}
							for i, w := range wts {
								w := w
								if w.Path == "" {
									continue
								}
								active := samePath(w.Path, currentCwd) || (w.Main && samePath(currentCwd, repoPath))
								text := worktreeName(w)
								if w.Main {
									text = i18n.T("main worktree", "主工作树")
								}
								tag, tagMono := "", false
								if w.Branch != "" {
									tag, tagMono = w.Branch, true
								}
								if w.Detached {
									tag, tagMono = i18n.T("detached", "游离 HEAD"), false
								}
								_ = i
								a.workspacePickerRow(workspacePickerRow{
									label: "workspace worktree " + w.Path, text: text, icon: jui.IconWorktree,
									active: active, tag: tag, tagMono: tagMono, busy: busyNow,
									onClick: func() {
										if active {
											a.setWorkspaceOpen(false)
											a.publishUI()
											return
										}
										mainRepo := repoPath
										if len(wts) > 0 && wts[0].Path != "" {
											mainRepo = wts[0].Path
										}
										nextRepo, nextWT := mainRepo, w.Path
										if w.Main || samePath(w.Path, mainRepo) {
											nextRepo, nextWT = w.Path, ""
										}
										if !a.setActiveChatWorkspace(nextRepo, nextWT) {
											a.workspace.err = i18n.T("This worktree is outside the project folder", "该工作树不在项目目录内")
											a.publishUI()
											return
										}
										a.setWorkspaceOpen(false)
										a.publishUI()
									},
								})
							}
						}

					default: // branches and new branch
						label := i18n.T("Branches", "分支")
						ui.Row().Style(s.Width(s.Fill), s.Height(20), s.Padding(0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
							ui.Text(label).Style(s.FontSize(9.5), s.TextColor(s.Palette.TextMuted))
							if worktreePath != "" {
								ui.Text(filepath.Base(worktreePath)).Style(s.Font("monospace"), s.FontSize(9.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
							} else if repoPath != "" && hasProj && !samePath(repoPath, proj.Path) {
								ui.Text(workspaceRepoDisplayName(proj, repoPath)).Style(s.Font("monospace"), s.FontSize(9.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
							}
						})

						if pg == workspacePageNewBranch {
							inputSig := a.bindString(&a.workspace.newBranch)
							row := ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center), s.Radius(jui.RadiusSM), s.Background(s.Palette.SurfaceHover)).Children(func() {
								ui.Icon(jui.IconBranch).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
								in := ui.TextInput(inputSig).Placeholder(i18n.T("New branch name", "新分支名"))
								in.OnSubmit(func() {
									name := strings.TrimSpace(inputSig.Peek())
									if name == "" {
										return
									}
									a.workspace.newBranch = name
									a.createGitBranch(name)
									a.publishUI()
								})
								in.Label("workspace new branch input")
								in.AutoFocus()
								in.Style(s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0), s.Font("monospace"), s.FontSize(textSize(textCode, -0.5)), s.TextColor(s.Palette.Text), s.Background(s.Transparent), s.BorderWidth(0))
							})
							_ = row
						}

						if repoPath == "" {
							ui.Text(i18n.T("Pick a repository first", "先选择仓库")).Style(s.Padding(jui.Space8, jui.Space8), s.FontSize(11), s.TextColor(s.Palette.TextMuted))
						}
						curBranch := sum.branch
						branchWT := map[string]model.Worktree{}
						for _, w := range wts {
							if w.Branch != "" {
								if _, exists := branchWT[w.Branch]; !exists {
									branchWT[w.Branch] = w
								}
							}
						}
						for _, b := range brs {
							b := b
							active := b.Name == curBranch || (curBranch == "" && b.Current)
							tag, tagMono, good := "", false, false
							if active {
								tag, good = i18n.T("current", "当前"), true
							} else if w, ok := branchWT[b.Name]; ok {
								if w.Main {
									tag = i18n.T("main worktree", "主工作树")
								} else {
									tag, tagMono = worktreeName(w), true
								}
							}
							a.workspacePickerRow(workspacePickerRow{
								label: "workspace branch " + b.Name, text: b.Name, icon: jui.IconBranch,
								active: active, tag: tag, tagMono: tagMono, tagGood: good, busy: busyNow,
								onClick: func() {
									if active && b.Name == curBranch {
										a.setWorkspaceOpen(false)
										a.publishUI()
										return
									}
									a.switchGitBranch(b.Name)
									a.publishUI()
								},
							})
						}
						if len(brs) == 0 {
							if repoPath == "" {
								// The "pick a repository" line above already says it.
							} else if curBranch != "" {
								a.workspacePickerRow(workspacePickerRow{
									label: "workspace branch " + curBranch, text: curBranch, icon: jui.IconBranch,
									active: true, tag: i18n.T("current", "当前"), tagGood: true, busy: busyNow,
									onClick: func() { a.setWorkspaceOpen(false); a.publishUI() },
								})
							} else if waiting {
								ui.Text(i18n.T("Reading branches…", "正在读取分支…")).Style(s.Padding(jui.Space8, jui.Space8), s.FontSize(11), s.TextColor(s.Palette.TextMuted))
							} else if repoPath != "" {
								ui.Text(i18n.T("No branches yet", "还没有分支")).Style(s.Padding(jui.Space8, jui.Space8), s.FontSize(11), s.TextColor(s.Palette.TextMuted))
							}
						}
						if pg != workspacePageNewBranch && repoPath != "" {
							a.workspacePickerRow(workspacePickerRow{
								label: "workspace new branch", text: i18n.T("New branch and switch…", "新建分支并切换…"), icon: jui.IconPlus,
								plus: true, busy: busyNow,
								onClick: func() {
									a.workspace.page = workspacePageNewBranch
									a.setWorkspaceNewBranch("")
									a.workspace.err = ""
									a.publishUI()
								},
							})
						}
					}
				})
			})
		})
	})
}
