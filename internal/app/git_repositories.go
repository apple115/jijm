package app

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"jijm/internal/hc"
)

const gitDiscoverDirs = 128
const gitDiscoverEntries = 8192
const gitDiscoverDepth = 5

type gitRepositories struct {
	base     gitRequest
	paths    []string
	selected string
	loading  bool
	limited  bool
	err      string
	seq      int
	cancel   context.CancelFunc
}

type gitDiscovery struct {
	paths   []string
	limited bool
	err     string
}

// Discovery uses the same machine.exec route locally and remotely. Plain ls -p
// does not follow directory symlinks. Queue, depth, entry count and time are bounded.
func discoverGitRepositories(ctx context.Context, client execCaller, base gitRequest) gitDiscovery {
	result := gitDiscovery{}
	runner := hcGitRunner{exec: client, timeout: gitExecTimeout}
	seen := map[string]bool{}
	add := func(dir string) {
		res, err := runner.Exec(ctx, base.on, dir, []string{"git", "rev-parse", "--show-toplevel"})
		root := strings.TrimSuffix(res.Stdout, "\n")
		if err == nil && res.Code == 0 && !res.Truncated && root != "" && !seen[root] {
			seen[root] = true
			result.paths = append(result.paths, root)
		}
	}
	add(base.cwd)
	type directory struct {
		path  string
		depth int
	}
	queue := []directory{{base.cwd, 0}}
	visited, entriesSeen := 0, 0
	for len(queue) > 0 {
		if ctx.Err() != nil || visited >= gitDiscoverDirs || entriesSeen >= gitDiscoverEntries {
			result.limited = true
			break
		}
		dir := queue[0]
		queue = queue[1:]
		visited++
		res, err := client.Exec(ctx, hc.ExecSpec{On: base.on, Cwd: dir.path, Argv: []string{"ls", "-1Ap", "--", dir.path}, Timeout: 3 * time.Second})
		entries, err := parseDirEntries(res, err)
		if err != nil {
			result.err = err.Error()
			continue
		}
		if res.Truncated {
			result.limited = true
			continue
		}
		// Validate .git markers with Git itself, including linked worktree .git files.
		for _, entry := range entries {
			if entry.Name == ".git" {
				add(dir.path)
				break
			}
		}
		for _, entry := range entries {
			entriesSeen++
			if entriesSeen >= gitDiscoverEntries {
				result.limited = true
				break
			}
			if !entry.Dir || skipGitDiscoveryDir(entry.Name) {
				continue
			}
			if dir.depth >= gitDiscoverDepth || visited+len(queue) >= gitDiscoverDirs {
				result.limited = true
				continue
			}
			queue = append(queue, directory{filepath.Join(dir.path, entry.Name), dir.depth + 1})
		}
	}
	sort.Strings(result.paths)
	return result
}

func skipGitDiscoveryDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "node_modules", "vendor", "target", "build", "dist", "coverage", "__pycache__":
		return true
	}
	return false
}

func sameGitBase(a, b gitRequest) bool { return a.runID == b.runID && a.on == b.on && a.cwd == b.cwd }

func (a *App) ensureGitRepositories(force bool) {
	base, ok := a.gitBaseTarget()
	if !ok {
		a.resetGitRepositories()
		return
	}
	r := &a.git.repositories
	if !force && sameGitBase(r.base, base) {
		return
	}
	if r.cancel != nil {
		r.cancel()
	}
	r.seq++
	if !sameGitBase(r.base, base) {
		r.paths = nil
		r.selected = ""
		if r.base.runID != "" {
			a.clearGitSelection()
		}
	}
	r.base, r.err, r.limited = base, "", false
	client := a.hc
	if client == nil {
		r.loading = false
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
	r.cancel, r.loading = cancel, true
	seq := r.seq
	go func() {
		defer cancel()
		result := discoverGitRepositories(ctx, client, base)
		a.submit(func() { a.applyGitRepositories(seq, base, result) })
	}()
}

func (a *App) applyGitRepositories(seq int, base gitRequest, result gitDiscovery) {
	r := &a.git.repositories
	current, ok := a.gitBaseTarget()
	if !a.git.open || seq != r.seq || !ok || !sameGitBase(current, base) {
		return
	}
	r.paths, r.limited, r.err, r.loading = result.paths, result.limited, result.err, false
	// A project may be a container of repositories rather than a checkout.
	if r.selected == "" && len(r.paths) > 0 {
		choice := r.paths[0]
		for _, path := range r.paths {
			if pathWithin(path, base.cwd) {
				choice = path
				break
			}
		}
		// Discovery can finish after a person has already chosen a worktree.
		// Establish its repository without undoing that newer choice.
		if a.git.worktreePath != "" {
			r.selected = choice
			return
		}
		a.selectGitRepository(choice)
	}
}

func (a *App) resetGitRepositories() {
	r := &a.git.repositories
	if r.cancel != nil {
		r.cancel()
	}
	*r = gitRepositories{seq: r.seq + 1}
}

func (a *App) selectGitRepository(path string) {
	r := &a.git.repositories
	valid := false
	for _, candidate := range r.paths {
		if candidate == path {
			valid = true
			break
		}
	}
	if !valid || r.selected == path {
		return
	}
	r.selected = path
	a.git.worktreePath, a.git.worktreeID = "", ""
	a.clearGitSelection()
	a.loadGit()
}

func (a *App) refreshGitRepositories() { a.ensureGitRepositories(true); a.loadGit() }

// gitRepositoriesAreWorktrees reports whether discovery found exactly the
// worktrees the header already lists. The worktree selector then names every
// target once; the repository row would only repeat it.
func (a *App) gitRepositoriesAreWorktrees() bool {
	worktrees := a.git.data.Worktrees
	if len(worktrees) < 2 || len(a.git.repositories.paths) == 0 {
		return false
	}
	paths := make(map[string]bool, len(worktrees))
	for _, w := range worktrees {
		paths[filepath.Clean(w.Path)] = true
	}
	for _, path := range a.git.repositories.paths {
		if !paths[filepath.Clean(path)] {
			return false
		}
	}
	return true
}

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
			ui.Icon(c, iconFolder).FontSize(11).TextColor(t.TextMuted)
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
			ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Warning).Tooltip(tip)
		}
	})
}
