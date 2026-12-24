package app

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func (a *App) gitRepositorySelector() {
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

	choice := r.selected
	if choice == "" {
		choice = a.git.req.cwd
	}
	label := filepath.Base(choice)
	if rel, err := filepath.Rel(r.base.cwd, choice); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		label = rel
	}
	sig := ui.NewSignal(choice)
	ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Padding(jui.Space8, jui.Space12), s.Align(s.Center)).Children(func() {
		pick := ui.SelectBase(sig)
		trigger := pick.Trigger.Style(s.Grow(1), s.Padding(jui.Space4, jui.Space8), s.Hover(s.Background(s.Palette.SurfaceHover))).
			Label("git repository").Tooltip(choice)
		trigger.Children(func() {
			ui.Icon(jui.IconFolder).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			ui.Text(label).Style(s.SingleLine(true), s.Font("monospace"), s.FontSize(textSize(textCode, 0)), s.Grow(1))
		})
		pick.Popup(func(panel ui.Element) {
			panel.Style(jui.PopoverMotion(), s.Padding(jui.Space4), s.Radius(jui.RadiusSM), s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
			row := 0
			ui.For(r.paths, func(path string) string { return path }, func(path string) {
				i := row
				row++
				item := pick.Item(path).Style(s.Padding(jui.Space4, jui.Space8), s.Focused(s.Background(s.Palette.SurfaceHover)), jui.ItemStagger(i), jui.ItemColorMotion()).Tooltip(path)
				item.Children(func() {
					ui.Text(path).Style(s.SingleLine(true), s.Font("monospace"), s.FontSize(textSize(textCode, 0)))
				})
			})
		})
		pick.Trigger.OnChange(func() {
			a.selectGitRepository(sig.Peek())
			a.publishUI()
		})
		ui.Show(sel(a, func() bool { return r.loading }), func() {
			a.spinner("git-discovery", s.Palette.TextMuted)
		})
		ui.Show(sel(a, func() bool { return r.limited || r.err != "" }), func() {
			tip := r.err
			if r.limited {
				tip = fmt.Sprintf("仓库扫描上限：%d 层 / %d 目录 / %d 条目", gitDiscoverDepth, gitDiscoverDirs, gitDiscoverEntries) + "\n" + tip
			}
			ui.Icon(jui.IconAlert).Style(s.FontSize(11), s.TextColor(s.Palette.Warning)).Tooltip(tip)
		})
	})
}
