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
)

// gitTreeLocate is the search target and a sequence number: the sequence
// makes Enter locate the same commit again with a fresh scroll and highlight.
type gitTreeLocate struct {
	hash string
	seq  int
}

var gitTreeTagIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none"><path d="M3.75 3.75H11L20.25 13 13 20.25 3.75 11Z" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/><path d="M7.5 7.5A1.25 1.25 0 1 1 10 7.5A1.25 1.25 0 1 1 7.5 7.5Z" fill="currentColor"/></svg>`))

// chatGitTreeShown reports that the chat tools card is showing the Tree tab.
// The wide Git workspace has its own tabs, so Tree is only active here.
func (a *App) chatGitTreeShown() bool {
	return a.git.chatTree && a.git.open && !a.gitToolsShown() && a.activeBotChat() == nil && a.inspector.tab == inspectorGit
}

// switchChatGitTree selects the Tree tab without touching History's selected
// commit or the Changes pane's selection.
func (a *App) switchChatGitTree() {
	if a.git.chatTree {
		return
	}
	a.closeGitReview()
	a.git.chatTree = true
	a.clearChatGitTreeSearch()
	if a.liveGitPanel() {
		a.loadLiveGitDetails()
	}
}

// clearChatGitTreeSearch clears the transient query and located commit, and
// pushes the cleared query back through the bound input signal.
func (a *App) clearChatGitTreeSearch() {
	a.git.treeSearch = ""
	a.git.treeLocate = ""
	a.git.treeLocateSeq++
	a.syncBindings()
}

// chatGitTreeSearch is the small Tree-only toolbar search: it locates and
// highlights a commit without filtering the topology.
func (a *App) chatGitTreeSearch() {
	c := ui.Current()
	t := c.Theme()
	query := a.bindString(&a.git.treeSearch)
	row := ui.Row().Label("git tree search").Style(
		s.Grow(1), s.MinWidth(72), s.Height(22), s.Margin(0, 2),
		s.Padding(0, jui.Space4, 0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center),
		s.Radius(jui.RadiusXS), s.BorderWidth(0.5), s.BorderColor(s.Transparent),
		s.Background(s.Palette.SurfaceHover),
		s.FocusWithin(s.Background(t.Background), s.BorderColor(t.Border)),
	)
	row.Children(func() {
		ui.Icon(jui.IconSearch).Style(s.FontSize(10), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
		in := ui.TextInputBase(query)
		in.Label("git tree search input")
		in.Placeholder("搜索分支 / 标签")
		in.Style(s.Grow(1), s.MinWidth(0), s.Height(20), s.Padding(0), s.BorderWidth(0),
			s.Background(s.Transparent), s.TextColor(s.Palette.Text),
			s.FontSize(textSize(textInterface, -1.5)))
		in.OnChange(func() {
			q := query.Peek()
			a.git.treeSearch = q
			if strings.TrimSpace(q) == "" && a.git.treeLocate != "" {
				a.git.treeLocate = ""
				a.publishUI()
			}
		})
		in.OnTextKey(func(k ui.TextKey) bool {
			switch k.Key {
			case ui.KeyEnter:
				q := strings.TrimSpace(k.Text())
				if q == "" {
					return true
				}
				a.git.treeSearch = k.Text()
				if target, ok := findGitTreeCommit(a.git.data.Log.Commits, q, gitTreeLocalBranches(a.git.data)); ok {
					a.git.treeLocate = target.Hash
					a.git.treeLocateSeq++
				} else {
					c.Toast("没有匹配「" + q + "」的分支、标签或提交")
				}
				a.publishUI()
				return true
			case ui.KeyEscape:
				query.Set("")
				a.git.treeSearch = ""
				a.git.treeLocate = ""
				a.git.treeLocateSeq++
				a.publishUI()
				return true
			}
			return false
		})
		ui.Show(func() bool { return query.Get() != "" }, func() {
			clear := ui.ButtonBase().Label("clear git tree search").Tooltip("清空").
				Style(s.Width(14), s.Height(14), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center),
					s.TextColor(jui.InkTertiaryColor(t)), s.Hover(s.Background(s.Palette.SurfacePressed))).
				Children(func() {
					ui.Icon(jui.IconEsc).Style(s.FontSize(8), s.TextColor(jui.InkTertiaryColor(t)))
				})
			clear.OnClick(func() {
				a.git.treeSearch = ""
				a.git.treeLocate = ""
				a.git.treeLocateSeq++
				query.Set("")
				in.Focus()
				a.publishUI()
			})
		})
	})
}

// chatGitTreePane is the read-only branch topology: one 32 DIP title row per
// commit, no time/hash/author in the row, no click-to-expand. Hover carries
// the omitted details; search only scrolls to and highlights a row.
func (a *App) chatGitTreePane() {
	commits := selFunc(a, func() []model.Commit {
		return slices.Clone(a.git.data.Log.Commits)
	}, slices.Equal)
	branches := selFunc(a, func() []string {
		names := make([]string, 0, len(a.git.data.Branches)+1)
		if a.git.data.Status.Branch != "" {
			names = append(names, a.git.data.Status.Branch)
		}
		for _, branch := range a.git.data.Branches {
			if branch.Name != "" {
				names = append(names, branch.Name)
			}
		}
		for _, worktree := range a.git.data.Worktrees {
			if worktree.Branch != "" {
				names = append(names, worktree.Branch)
			}
		}
		names = slices.Compact(slices.Sorted(slices.Values(names)))
		return names
	}, slices.Equal)
	locate := sel(a, func() gitTreeLocate {
		return gitTreeLocate{hash: a.git.treeLocate, seq: a.git.treeLocateSeq}
	})
	logErr := sel(a, func() string { return a.git.logErr })
	logLoading := sel(a, func() bool { return a.git.logLoading })
	truncated := sel(a, func() bool { return a.git.data.Log.Truncated })
	hasCommits := sel(a, func() bool { return len(a.git.data.Log.Commits) > 0 })

	ui.Show(hasCommits, func() {
		ui.ScrollView().Label("chat git tree").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Dynamic(func() {
				list := commits.Get()
				localNames := branches.Get()
				loc := locate.Get()
				errText := logErr.Get()
				loading := logLoading.Get()
				isTruncated := truncated.Get()

				localBranches := make(map[string]bool, len(localNames))
				for _, name := range localNames {
					localBranches[name] = true
				}
				if len(list) == 0 {
					text := "没有历史"
					if errText != "" {
						text = errText
					} else if loading {
						text = "正在加载…"
					}
					ui.Text(text).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space12, jui.Space12))
					return
				}

				rows := layoutGitGraph(list)
				graphWidth := gitGraphWidth(rows)
				byHash := make(map[string]model.Commit, len(list))
				for _, commit := range list {
					if commit.Hash != "" {
						byHash[commit.Hash] = commit
					}
				}
				now := time.Now()
				ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space4, jui.Space4, jui.Space8, jui.Space4)).Children(func() {
					for i := range list {
						commit := list[i]
						refs := parseGitTreeRefs(commit.Refs, localBranches)
						located := loc.hash != "" && commit.Hash == loc.hash
						row := a.gitTreeCommitRow(commit, rows[i], refs, graphWidth, located, byHash, now)
						if located {
							row.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Center, Animation: &ui.Smooth})
						}
					}
					if errText != "" {
						ui.Text(errText).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.Danger), s.Padding(jui.Space8, jui.Space8))
					}
					if isTruncated && a.currentLogLimit() < gitLogMax {
						more := ui.ButtonBase().Label("load more git tree log").Style(
							s.Width(s.Fill), s.Height(30), s.Radius(jui.RadiusSM), s.Margin(4, 0, 0, 0),
							s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8),
							s.When(!loading, s.Hover(s.Background(s.Palette.SurfaceHover))),
						).Disabled(loading)
						more.Children(func() {
							if loading {
								a.spinner("git-tree-more", s.Palette.TextMuted)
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
		ui.Dynamic(func() {
			text := "没有历史"
			if errText := logErr.Get(); errText != "" {
				text = errText
			} else if logLoading.Get() {
				text = "正在加载…"
			}
			ui.Text(text).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space12, jui.Space12))
		})
	})
}

func (a *App) gitTreeCommitRow(commit model.Commit, row gitGraphRow, refs []gitTreeRef, graphWidth float32, located bool, byHash map[string]model.Commit, now time.Time) ui.Element {
	t := ui.Current().Theme()
	subjectWeight := 400
	if located {
		subjectWeight = 500
	}
	hasHead := false
	for _, ref := range refs {
		if ref.Kind == gitTreeRefHead {
			hasHead = true
			break
		}
	}
	rowEl := ui.Row().Label("git tree commit "+commit.Hash).Style(
		s.Width(s.Fill), s.Height(gitTreeRowHeight), s.Padding(0, jui.Space8, 0, jui.SpaceTight), s.Radius(jui.RadiusSM),
		s.Gap(jui.Space8), s.Align(s.Center),
		s.When(located, s.Background(s.Palette.SurfacePressed)),
		s.When(!located, s.Hover(s.Background(s.Palette.SurfaceHover))),
	).Tooltip(gitTreeCommitTooltip(commit, row, refs, byHash, now))
	rowEl.Draw(func(p *ui.Painter, r ui.Rect) {
		paintGitTreeGraph(p, r, row, commit, hasHead, located, t)
	})
	rowEl.Children(func() {
		ui.Box().Style(s.Width(graphWidth), s.Height(gitTreeRowHeight), s.NoShrink(true))
		ui.Text(commit.Subject).Style(
			s.FontSize(textSize(textInterface, 0.5)),
			s.FontWeight(subjectWeight),
			s.TextColor(s.Palette.Text),
			s.SingleLine(true), s.MinWidth(0), s.Grow(1),
		)
		if len(refs) > 0 {
			gitTreeRefsRow(refs, t)
		}
	})
	return rowEl
}

func gitTreeRefsRow(refs []gitTreeRef, t *ui.Theme) {
	const maxShown = 2
	shown := refs
	if len(shown) > maxShown {
		shown = shown[:maxShown]
	}
	ui.Row().Style(s.MaxWidth(190), s.MinWidth(0), s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true), s.Overflow(s.Clip)).Children(func() {
		for _, ref := range shown {
			gitTreeRefChip(ref, t)
		}
		if len(refs) > maxShown {
			rest := make([]string, 0, len(refs)-maxShown)
			for _, ref := range refs[maxShown:] {
				rest = append(rest, ref.Label)
			}
			ui.Text("+"+strconv.Itoa(len(rest))).Style(
				s.Font("monospace"), s.FontSize(textSize(textCode, -2.5)),
				s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true),
			).Tooltip(strings.Join(rest, "、"))
		}
	})
}

func gitTreeRefChip(ref gitTreeRef, t *ui.Theme) {
	bg, fg, border := gitTreeRefColors(t, ref.Kind)
	weight := 500
	if ref.Kind == gitTreeRefHead {
		weight = 600
	}
	var icon *ui.SVG
	switch ref.Kind {
	case gitTreeRefTag:
		icon = gitTreeTagIcon
	case gitTreeRefRemote:
		icon = jui.IconCloud
	default:
		icon = jui.IconBranch
	}
	chip := ui.Row().Label("git tree ref "+ref.Label).Tooltip(ref.Label).Style(
		s.Height(15), s.MaxWidth(90), s.MinWidth(0), s.Shrink(1), s.Padding(0, jui.Space4),
		s.Radius(jui.RadiusXS), s.Gap(jui.SpaceTight), s.Align(s.Center), s.Overflow(s.Clip),
		s.BorderWidth(0.5), s.BorderColor(border), s.Background(bg),
	)
	chip.Children(func() {
		ui.Icon(icon).Style(s.FontSize(8), s.TextColor(fg), s.NoShrink(true))
		ui.Text(ref.Label).Style(
			s.Font("monospace"), s.FontSize(textSize(textCode, -2.5)),
			s.FontWeight(weight), s.TextColor(fg),
			s.SingleLine(true), s.MinWidth(0), s.Shrink(1),
		)
	})
}

func gitTreeRefColors(t *ui.Theme, kind gitTreeRefKind) (bg, fg, border s.Color) {
	if t.Dark {
		switch kind {
		case gitTreeRefHead:
			return s.Hex("#203247"), s.Hex("#B9D5EE"), s.RGBA(159, 194, 224, 0.28)
		case gitTreeRefBranch:
			return s.Hex("#1E2933"), s.Hex("#9FC2E0"), s.Transparent
		case gitTreeRefTag:
			return s.Hex("#2D261C"), s.Hex("#DDBB7C"), s.RGBA(221, 187, 124, 0.18)
		default:
			return s.Transparent, s.Hex("#B5B3AD"), s.Hex("#393936")
		}
	}
	switch kind {
	case gitTreeRefHead:
		return s.Hex("#EAF1F8"), s.Hex("#274F7D"), s.RGBA(47, 90, 139, 0.22)
	case gitTreeRefBranch:
		return s.Hex("#F1F4F8"), s.Hex("#2F5A8B"), s.Transparent
	case gitTreeRefTag:
		return s.Hex("#F6F0E6"), s.Hex("#7A5B27"), s.RGBA(122, 91, 39, 0.14)
	default:
		return s.Transparent, s.Hex("#67665F"), s.Hex("#E1E0DB")
	}
}

var gitTreeLaneLight = []string{"#3F63A0", "#559172", "#C26C79", "#B5884B", "#7E65AB"}
var gitTreeLaneDark = []string{"#82ABE0", "#7DBD9C", "#DC96A2", "#D4AF78", "#B69EDB"}

func gitTreeLaneColor(t *ui.Theme, lane int) s.Color {
	palette := gitTreeLaneLight
	if t.Dark {
		palette = gitTreeLaneDark
	}
	if lane < 0 {
		lane = 0
	}
	return s.Hex(palette[lane%len(palette)])
}

func paintGitTreeGraph(p *ui.Painter, r ui.Rect, row gitGraphRow, commit model.Commit, hasHead, located bool, t *ui.Theme) {
	top, bottom := r.Y, r.Y+gitTreeRowHeight
	mid := top + gitTreeRowHeight/2
	graphLeft := r.X + 2
	xOf := func(lane int) float32 {
		return graphLeft + gitLaneWidth/2 + float32(lane)*gitLaneWidth
	}
	line := func(x1, y1, x2, y2 float32, color s.Color) {
		var path ui.Path
		path.MoveTo(x1, y1).LineTo(x2, y2).Cap(ui.ButtCap)
		p.StrokePath(&path, gitTreeStroke, color)
	}
	curve := func(x1, y1, c1y, c2y, x2, y2 float32, color s.Color) {
		var path ui.Path
		path.MoveTo(x1, y1).CubeTo(x1, c1y, x2, c2y, x2, y2)
		p.StrokePath(&path, gitTreeStroke, color)
	}

	for _, lane := range row.through {
		x := xOf(lane)
		line(x, top-0.5, x, bottom+0.5, gitTreeLaneColor(t, lane))
	}
	inMid := (mid - top) / 2
	for _, from := range row.incoming {
		x0, x1 := xOf(from), xOf(row.lane)
		curve(x0, top, top+inMid*0.85, mid-inMid*0.85, x1, mid, gitTreeLaneColor(t, from))
	}
	if row.ownExisted {
		x := xOf(row.lane)
		line(x, top-0.5, x, mid, gitTreeLaneColor(t, row.lane))
	}
	outMid := (bottom - mid) / 2
	for _, to := range row.edges {
		if to == row.lane {
			x := xOf(row.lane)
			line(x, mid, x, bottom+0.5, gitTreeLaneColor(t, row.lane))
			continue
		}
		x0, x1 := xOf(row.lane), xOf(to)
		curve(x0, mid, mid+outMid*0.85, bottom-outMid*0.85, x1, bottom, gitTreeLaneColor(t, to))
	}

	nodeX := xOf(row.lane)
	nodeColor := gitTreeLaneColor(t, row.lane)
	kind := gitNodeKindOf(commit, row)
	if kind == gitNodeMerge || kind == gitNodeJunction {
		rowBg := t.Background
		if located {
			rowBg = t.SurfacePressed
		} else if p.Hovered() {
			rowBg = t.SurfaceHover
		}
		var fill ui.Path
		fill.Circle(nodeX, mid, gitTreeRingRadius)
		p.FillPath(&fill, rowBg)
		var ring ui.Path
		ring.Circle(nodeX, mid, gitTreeRingRadius)
		p.StrokePath(&ring, gitTreeStroke, nodeColor)
		return
	}
	if hasHead {
		var halo ui.Path
		halo.Circle(nodeX, mid, 6.5)
		p.FillPath(&halo, nodeColor.Alpha(0.09))
		var haloRing ui.Path
		haloRing.Circle(nodeX, mid, 6.5)
		p.StrokePath(&haloRing, 1.2, nodeColor.Alpha(0.35))
	}
	var dot ui.Path
	dot.Circle(nodeX, mid, gitTreeDotRadius)
	p.FillPath(&dot, nodeColor)
}
