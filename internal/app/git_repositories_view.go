package app

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func (a *App) gitRepositorySelector(c *ui.Context) {
	r := &a.git.repositories
	// A single repository needs no picker; the header already names the
	// working tree. The same holds when every repository is a worktree the
	// header's selector already offers. Keep the row while discovery is
	// running, failed or truncated so its status stays visible.
	if len(r.paths) <= 1 && !r.loading && r.err == "" && !r.limited {
		return
	}
	if a.gitRepositoriesAreWorktrees() && !r.loading && r.err == "" && !r.limited {
		return
	}
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(6).Padding(6, 12).AlignItems(ui.Center).Children(func() {
		choice := r.selected
		if choice == "" {
			choice = a.git.req.cwd
		}
		sel := ui.SelectBase(c, &choice)
		sel.Trigger.Label("git repository").Tooltip(choice).Grow(1).Padding(3, 6).Children(func() {
			ui.Icon(c, jui.IconFolder).FontSize(11).TextColor(t.TextMuted)
			label := filepath.Base(choice)
			if rel, err := filepath.Rel(r.base.cwd, choice); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
				label = rel
			}
			ui.Text(c, label).SingleLine().Font("monospace").FontSize(textSize(textCode, 0)).Grow(1)
		})
		sel.Popup(func(panel ui.Element) {
			panel.Padding(4).Radius(6).Background(t.Surface).Border(0.5, t.Border)
			for _, path := range r.paths {
				item := sel.Item(path).Padding(5, 6).Tooltip(path)
				if item.Highlighted() {
					item.Background(t.SurfaceHover)
				}
				item.Children(func() { ui.Text(c, path).SingleLine().Font("monospace").FontSize(textSize(textCode, 0)) })
			}
		})
		if sel.Trigger.Changed() {
			a.selectGitRepository(choice)
		}
		if r.loading {
			a.spinner(c, "git-discovery", t.TextMuted)
		}
		if r.limited || r.err != "" {
			tip := r.err
			if r.limited {
				tip = fmt.Sprintf("仓库扫描上限：%d 层 / %d 目录 / %d 条目", gitDiscoverDepth, gitDiscoverDirs, gitDiscoverEntries) + "\n" + tip
			}
			ui.Icon(c, jui.IconAlert).FontSize(11).TextColor(t.Warning).Tooltip(tip)
		}
	})
}
