package app

import "jijm/internal/git"

type workbenchWorktree struct {
	Path   string
	Branch string
}

func workbenchWorktrees(ws []git.Worktree) []workbenchWorktree {
	out := make([]workbenchWorktree, 0, len(ws))
	for _, w := range ws {
		out = append(out, workbenchWorktree{Path: w.Path, Branch: w.Branch})
	}
	return out
}
