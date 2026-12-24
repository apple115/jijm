package git

import (
	"context"
	"errors"
	"fmt"
	"jijm/internal/model"
	"sort"
	"strconv"
	"strings"
)

const (
	stashListLimit      = 100
	logSearchDefault    = 50
	logSearchMax        = 200
	stashRefPrefix      = "stash@{"
	stashRefSuffix      = "}"
	commitHashMinLength = 4
	commitHashMaxLength = 64
)

var ErrInvalidRef = errors.New("git: invalid ref")

type Stash = model.GitStash

type LogQuery = model.GitLogQuery

func (r *Repo) Stashes(ctx context.Context) ([]Stash, error) {
	res, err := r.run(ctx, argv("stash", "list", "--format=%gd%x00%gs%x00%ct")...)
	if err != nil {
		return nil, err
	}
	stashes := parseStashes(res.Stdout)
	if len(stashes) > stashListLimit {
		stashes = stashes[:stashListLimit]
	}
	return stashes, nil
}

func parseStashes(out string) []Stash {
	var stashes []Stash
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, "\x00", 3)
		if len(fields) != 3 {
			continue
		}
		at, _ := strconv.ParseInt(fields[2], 10, 64)
		stashes = append(stashes, Stash{Ref: fields[0], Message: fields[1], Time: at})
	}
	return stashes
}

func (r *Repo) LogSearch(ctx context.Context, q LogQuery) (Log, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = logSearchDefault
	}
	if limit > logSearchMax {
		limit = logSearchMax
	}
	text := strings.TrimSpace(q.Text)
	author := strings.TrimSpace(q.Author)

	args := []string{"log", "-n", strconv.Itoa(limit), "--no-color",
		"--regexp-ignore-case", "--fixed-strings", "--exclude=refs/stash", "--all", "--format=" + logFormat}
	if text != "" {
		args = append(args, "--grep="+text)
	}
	if author != "" {
		args = append(args, "--author="+author)
	}
	res, err := r.run(ctx, argv(args...)...)
	if err != nil {
		return Log{}, err
	}
	commits, err := parseLog(res.Stdout, res.Truncated)
	if err != nil {
		return Log{}, err
	}

	if isHexPrefix(text) {
		if exact, ok := r.exactCommit(ctx, text); ok {
			commits = append(commits, exact)
		}
	}
	commits = dedupeCommits(commits)
	sort.SliceStable(commits, func(i, j int) bool { return commits[i].Time > commits[j].Time })
	if len(commits) > limit {
		commits = commits[:limit]
	}
	return Log{Commits: commits, Truncated: res.Truncated}, nil
}

func (r *Repo) exactCommit(ctx context.Context, hash string) (Commit, bool) {
	res, err := r.run(ctx, argv("show", "-s", "--no-color", "--format="+logFormat, hash)...)
	if err != nil || res.Code != 0 {
		return Commit{}, false
	}
	commits, err := parseLog(res.Stdout, res.Truncated)
	if err != nil || len(commits) == 0 {
		return Commit{}, false
	}
	return commits[0], true
}

func dedupeCommits(commits []Commit) []Commit {
	seen := make(map[string]bool, len(commits))
	out := commits[:0]
	for _, commit := range commits {
		if seen[commit.Hash] {
			continue
		}
		seen[commit.Hash] = true
		out = append(out, commit)
	}
	return out
}

func (r *Repo) StashApply(ctx context.Context, ref string) error {
	return r.stashOp(ctx, "apply", ref)
}

func (r *Repo) StashPop(ctx context.Context, ref string) error {
	return r.stashOp(ctx, "pop", ref)
}

func (r *Repo) StashDrop(ctx context.Context, ref string) error {
	return r.stashOp(ctx, "drop", ref)
}

func (r *Repo) stashOp(ctx context.Context, op, ref string) error {
	if !validStashRef(ref) {
		return fmt.Errorf("%w: stash ref %q", ErrInvalidRef, ref)
	}
	_, err := r.run(ctx, argv("stash", op, ref)...)
	return err
}

func (r *Repo) CherryPick(ctx context.Context, commit string) error {
	if !validCommit(commit) {
		return fmt.Errorf("%w: commit %q", ErrInvalidRef, commit)
	}
	_, err := r.run(ctx, argv("cherry-pick", commit)...)
	return err
}

func (r *Repo) CherryPickAbort(ctx context.Context) error {
	_, err := r.run(ctx, argv("cherry-pick", "--abort")...)
	return err
}

func (r *Repo) CreateBranchAt(ctx context.Context, name, commit string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return ErrEmptyBranch
	}
	commit = strings.TrimSpace(commit)
	if commit == "" {
		return r.CreateBranch(ctx, name)
	}
	if !validCommit(commit) {
		return fmt.Errorf("%w: commit %q", ErrInvalidRef, commit)
	}
	_, err := r.run(ctx, argv("switch", "-c", name, commit)...)
	return err
}

func validStashRef(ref string) bool {
	if !strings.HasPrefix(ref, stashRefPrefix) || !strings.HasSuffix(ref, stashRefSuffix) {
		return false
	}
	digits := ref[len(stashRefPrefix) : len(ref)-len(stashRefSuffix)]
	if digits == "" {
		return false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func validCommit(commit string) bool {
	return isHexPrefix(commit) && len(commit) <= commitHashMaxLength
}

func isHexPrefix(text string) bool {
	if len(text) < commitHashMinLength || len(text) > commitHashMaxLength {
		return false
	}
	for _, r := range text {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		case r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}
