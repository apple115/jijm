package git

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// FileChanges is a fresh workspace snapshot. Counts include staged and
// unstaged edits separately; they are never attributed to a tool invocation.
type FileChanges struct {
	Diff           FileDiff
	Added, Deleted int
	Counted        bool
}

func (r *Repo) FileChanges(ctx context.Context, path string) (FileChanges, error) {
	out := FileChanges{Diff: FileDiff{Path: path}}
	literal := ":(literal)" + path
	tracked, err := r.run(ctx, argv("ls-files", "-z", "--", literal)...)
	if err != nil {
		return out, err
	}
	if tracked.Truncated {
		return out, fmt.Errorf("git file lookup was truncated")
	}
	if tracked.Stdout == "" {
		// A staged deletion has left the index but still owns a cached diff.
		tracked, err = r.run(ctx, argv("diff", "--cached", "--name-only", "-z", "--no-ext-diff", "--no-textconv", "--", literal)...)
		if err != nil {
			return out, err
		}
		if tracked.Truncated {
			return out, fmt.Errorf("git file lookup was truncated")
		}
	}
	if tracked.Stdout == "" {
		untracked, err := r.run(ctx, argv("ls-files", "--others", "--exclude-standard", "-z", "--", literal)...)
		if err != nil {
			return out, err
		}
		if untracked.Truncated {
			return out, fmt.Errorf("git file lookup was truncated")
		}
		if untracked.Stdout == "" {
			out.Diff.Work.Note = "no workspace diff"
			return out, nil
		}
		out.Diff, err = r.FileDiff(ctx, Entry{Path: path, X: "?", Y: "?"})
		if err != nil {
			return out, err
		}
		num, cut, err := r.diffOutput(ctx, true, argv("diff", "--no-index", "--numstat", "-z", "--no-ext-diff", "--no-textconv", "--", devNull, path)...)
		if err != nil {
			return out, err
		}
		out.Added, out.Deleted, out.Counted = fileNumstat(num, cut)
		return out, nil
	}
	out.Counted = true
	for _, staged := range []bool{true, false} {
		args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames"}
		if staged {
			args = append(args, "--cached")
		}
		patch, cut, err := r.diffOutput(ctx, false, argv(append(append([]string{}, args...), "--", literal)...)...)
		if err != nil {
			return out, err
		}
		d := Diff{Text: patch, Truncated: cut}
		if staged {
			out.Diff.Staged = d
		} else {
			out.Diff.Work = d
		}
		num, err := r.run(ctx, argv(append(append([]string{}, args...), "--numstat", "-z", "--", literal)...)...)
		if err != nil {
			return out, err
		}
		added, deleted, ok := fileNumstat(num.Stdout, num.Truncated)
		out.Added += added
		out.Deleted += deleted
		out.Counted = out.Counted && ok
	}
	if out.Diff.Staged.Text == "" && out.Diff.Work.Text == "" {
		out.Diff.Work.Note = "no workspace diff"
	}
	return out, nil
}

func fileNumstat(text string, truncated bool) (added, deleted int, ok bool) {
	if truncated || len(text) > maxDiffBytes || (text != "" && !strings.HasSuffix(text, "\x00")) {
		return 0, 0, false
	}
	parts := strings.Split(text, "\x00")
	for i := 0; i < len(parts)-1; i++ {
		fields := strings.SplitN(parts[i], "\t", 3)
		if len(fields) != 3 {
			return 0, 0, false
		}
		a, errA := strconv.Atoi(fields[0])
		d, errD := strconv.Atoi(fields[1])
		if errA != nil || errD != nil || a < 0 || d < 0 {
			return 0, 0, false
		}
		// --no-index -z encodes two names after an empty pathname, like a rename.
		if fields[2] == "" {
			if i+2 >= len(parts)-1 {
				return 0, 0, false
			}
			i += 2
		}
		added += a
		deleted += d
	}
	return added, deleted, true
}
