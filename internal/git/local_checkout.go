package git

import (
	"jijm/internal/fileutil"
	"os"
	"path/filepath"
	"strings"
)

// LinkedWorktreeMain reads a linked worktree's .git pointer and returns the
// main checkout it names. It is a pure local filesystem lookup behind the
// Git adapter, so UI code does not walk and read .git itself.
func LinkedWorktreeMain(worktree string) (string, bool) {
	info, err := os.Stat(filepath.Join(worktree, ".git"))
	if err != nil || info.IsDir() {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(worktree, ".git"))
	if err != nil {
		return "", false
	}
	line := strings.TrimSpace(string(data))
	rest, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return "", false
	}
	gitDir := strings.TrimSpace(rest)
	if gitDir == "" {
		return "", false
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(worktree, gitDir)
	}
	gitDir = filepath.Clean(gitDir)
	if filepath.Base(filepath.Dir(gitDir)) != "worktrees" || filepath.Base(filepath.Dir(filepath.Dir(gitDir))) != ".git" {
		return "", false
	}
	main := filepath.Dir(filepath.Dir(filepath.Dir(gitDir)))
	if main == "" || sameLocalPath(main, worktree) {
		return "", false
	}
	return main, true
}

// LocalCheckout finds the checkout root containing runCwd on this machine by
// walking up to the nearest .git entry.
func LocalCheckout(root, runCwd string) (checkout string, linked bool, ok bool) {
	dir := filepath.Clean(runCwd)
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			info, statErr := os.Stat(filepath.Join(dir, ".git"))
			return dir, statErr == nil && !info.IsDir(), true
		}
		if sameLocalPath(dir, root) {
			return "", false, false
		}
		parent := filepath.Dir(dir)
		if parent == dir || !fileutil.PathWithin(root, parent) {
			return "", false, false
		}
		dir = parent
	}
}

// ObservedCheckout resolves one tool-named path to the local checkout that
// contains it. A path inside a linked worktree resolves to its main checkout
// and worktree path; a linked worktree must belong to projectRoot.
func ObservedCheckout(projectRoot, engineCwd, raw string) (repo, worktree string, ok bool) {
	raw = strings.TrimSpace(raw)
	raw = strings.Trim(raw, "\"'`")
	if i := strings.IndexByte(raw, '='); i > 0 && strings.HasPrefix(raw, "-") {
		raw = raw[i+1:]
	}
	raw = strings.TrimSuffix(raw, ":")
	if raw == "" || raw == "." || raw == ".." || strings.HasPrefix(raw, "-") ||
		strings.ContainsAny(raw, "\x00\r\n\t*?[]") || strings.Contains(raw, "://") {
		return "", "", false
	}
	p := raw
	if !filepath.IsAbs(p) {
		p = filepath.Join(engineCwd, filepath.FromSlash(p))
	}
	p = filepath.Clean(p)
	dir := p
	if info, err := os.Stat(p); err == nil && !info.IsDir() {
		dir = filepath.Dir(p)
	} else if err != nil {
		dir = filepath.Dir(p)
	}
	for {
		gitEntry := filepath.Join(dir, ".git")
		if info, err := os.Stat(gitEntry); err == nil {
			if info.IsDir() {
				if fileutil.PathWithin(projectRoot, dir) {
					return dir, "", true
				}
				return "", "", false
			}
			if main, mainOK := LinkedWorktreeMain(dir); mainOK {
				if fileutil.PathWithin(projectRoot, main) || observedPathSame(projectRoot, main) {
					return filepath.Clean(main), dir, true
				}
			}
			return "", "", false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", false
		}
		dir = parent
	}
}

func sameLocalPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// observedPathSame also matches a root and its symlink-resolved form, as
// macOS temp directories and user paths can disagree on /var vs /private.
func observedPathSame(root, path string) bool {
	if sameLocalPath(root, path) {
		return true
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	return sameLocalPath(realRoot, realPath)
}
