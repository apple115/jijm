package git

import (
	"context"
	"errors"
	"fmt"
	"jijm/internal/model"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Runner interface {
	Exec(ctx context.Context, on, cwd string, argv []string) (Result, error)
}

type Result = model.GitResult

type Repo struct {
	Runner Runner
	On     string
	Cwd    string

	ContextLines int
}

func New(r Runner, on, cwd string) *Repo {
	return &Repo{Runner: r, On: on, Cwd: cwd}
}

var ErrNoRunner = model.ErrGitNoRunner

var ErrEmptyCommit = errors.New("git: empty commit hash")

var ErrEmptyBranch = errors.New("git: empty branch name")

var ErrEmptyPath = errors.New("git: empty path")

var ErrEmptyMessage = errors.New("git: empty commit message")

type CommandError struct {
	Argv   []string
	Result Result
	Err    error
}

func (e *CommandError) Error() string {
	if e.Result.Stderr != "" {
		return strings.TrimRight(e.Result.Stderr, "\n")
	}
	cmd := strings.Join(e.Argv, " ")
	switch {
	case e.Err != nil:
		return cmd + ": " + e.Err.Error()
	case e.Result.TimedOut:
		return cmd + ": timed out"
	default:
		return fmt.Sprintf("%s: exit %d", cmd, e.Result.Code)
	}
}

func (e *CommandError) Unwrap() error { return e.Err }

type ParseError struct {
	What string
	Line string
	Err  error
}

func (e *ParseError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("git: parse %s %q: %v", e.What, e.Line, e.Err)
	}
	return fmt.Sprintf("git: parse %s %q: unexpected format", e.What, e.Line)
}

func (e *ParseError) Unwrap() error { return e.Err }

const (
	maxDiffBytes = 1 << 20
	maxDiffLines = 2000
	logFormat    = "%x00%H%x1f%h%x1f%an%x1f%at%x1f%ae%x1f%P%x1f%D%x1f%s"

	branchFormat = "%(HEAD)%00%(refname:short)%00%(upstream:short)"

	devNull = "/dev/null"
)

func argv(args ...string) []string {
	out := make([]string, 0, 6+len(args))
	out = append(out, "git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false")
	return append(out, args...)
}

func (r *Repo) run(ctx context.Context, args ...string) (Result, error) {
	if r == nil || r.Runner == nil {
		return Result{}, ErrNoRunner
	}
	res, err := r.Runner.Exec(ctx, r.On, r.Cwd, args)
	if err != nil || res.TimedOut || res.Code != 0 {
		return res, &CommandError{Argv: args, Result: res, Err: err}
	}
	return res, nil
}

func (r *Repo) Status(ctx context.Context) (Status, error) {
	res, err := r.run(ctx, argv("status", "--porcelain=v1", "-z", "-b")...)
	if err != nil {
		return Status{}, err
	}
	return parseStatus(res.Stdout, res.Truncated)
}

func (r *Repo) contextArgs() []string {
	if r == nil || r.ContextLines <= 0 {
		return nil
	}
	return []string{"--unified=" + strconv.Itoa(r.ContextLines)}
}

func (r *Repo) Diff(ctx context.Context) (Diff, error) {
	args := append([]string{"diff", "--no-color"}, r.contextArgs()...)
	res, err := r.run(ctx, argv(args...)...)
	if err != nil {
		return Diff{}, err
	}
	text, cut := clamp(res.Stdout)
	return Diff{Text: text, Truncated: res.Truncated || cut}, nil
}

func (r *Repo) DiffStat(ctx context.Context) (Diff, error) {
	res, err := r.run(ctx, argv("diff", "--stat", "--no-color")...)
	if err != nil {
		return Diff{}, err
	}
	text, cut := clamp(res.Stdout)
	return Diff{Text: text, Truncated: res.Truncated || cut}, nil
}

func (r *Repo) CommitDiff(ctx context.Context, hash string) (Diff, error) {
	if hash == "" {
		return Diff{}, ErrEmptyCommit
	}
	diffArgs := append([]string{"diff", "--no-color", "--no-ext-diff"}, r.contextArgs()...)
	diffArgs = append(diffArgs, hash+"^", hash)
	res, err := r.run(ctx, argv(diffArgs...)...)
	if err != nil {
		showArgs := append([]string{"show", "--no-color", "--no-ext-diff"}, r.contextArgs()...)
		showArgs = append(showArgs, "--root", "--patch", "--format=", hash)
		res, err = r.run(ctx, argv(showArgs...)...)
		if err != nil {
			return Diff{}, err
		}
	}
	text, cut := clamp(res.Stdout)
	return Diff{Text: text, Truncated: res.Truncated || cut}, nil
}

func (r *Repo) FileDiff(ctx context.Context, e Entry) (FileDiff, error) {
	fd := FileDiff{Path: e.Path}
	if e.Path == "" {
		return fd, nil
	}
	if e.X == "?" && e.Y == "?" {
		fd.Untracked = true
		if isDirPath(e.Path) {

			fd.Staged = Diff{Note: "untracked directory"}
			return fd, nil
		}
		args := append([]string{"diff", "--no-color", "--no-ext-diff", "--no-index"}, r.contextArgs()...)
		args = append(args, "--", devNull, e.Path)
		text, truncated, err := r.diffOutput(ctx, true, argv(args...)...)
		fd.Staged = Diff{Text: text, Truncated: truncated}
		if err != nil && text == "" {
			fd.Staged.Note = diffFailureNote(err)
		}
		return fd, err
	}
	var first error
	paths := append([]string{"--"}, diffPaths(e)...)
	if e.X != " " && e.X != "?" {
		args := append([]string{"diff", "--cached", "--no-color", "--no-ext-diff"}, r.contextArgs()...)
		args = append(args, paths...)
		text, truncated, err := r.diffOutput(ctx, false, argv(args...)...)
		fd.Staged = Diff{Text: text, Truncated: truncated}
		if err != nil {
			first = err
		}
	}
	if e.Y != " " && e.Y != "?" {
		args := append([]string{"diff", "--no-color", "--no-ext-diff"}, r.contextArgs()...)
		args = append(args, paths...)
		text, truncated, err := r.diffOutput(ctx, false, argv(args...)...)
		fd.Work = Diff{Text: text, Truncated: truncated}
		if first == nil {
			first = err
		}
	}
	return fd, first
}

func diffPaths(e Entry) []string {
	if e.Orig != "" {
		return []string{e.Orig, e.Path}
	}
	return []string{e.Path}
}

func (r *Repo) diffOutput(ctx context.Context, allowOne bool, args ...string) (string, bool, error) {
	if r == nil || r.Runner == nil {
		return "", false, ErrNoRunner
	}
	res, err := r.Runner.Exec(ctx, r.On, r.Cwd, args)
	if err != nil || res.TimedOut || (res.Code != 0 && !(allowOne && res.Code == 1)) {
		return "", false, &CommandError{Argv: args, Result: res, Err: err}
	}
	text, cut := clamp(res.Stdout)
	return text, res.Truncated || cut, nil
}

func (r *Repo) WorktreeDiff(ctx context.Context) (FileDiff, error) {
	var fd FileDiff
	var first error

	stagedArgs := append([]string{"diff", "--cached", "--no-color", "--no-ext-diff"}, r.contextArgs()...)
	text, truncated, err := r.diffOutput(ctx, false, argv(stagedArgs...)...)
	fd.Staged = Diff{Text: text, Truncated: truncated}
	if err != nil {
		first = err
	}

	workArgs := append([]string{"diff", "--no-color", "--no-ext-diff"}, r.contextArgs()...)
	text, truncated, err = r.diffOutput(ctx, false, argv(workArgs...)...)
	fd.Work = Diff{Text: text, Truncated: truncated}
	if first == nil {
		first = err
	}

	status, err := r.Status(ctx)
	if err != nil {
		if first == nil {
			first = err
		}
		return fd, first
	}
	for _, e := range status.Entries {
		if e.X != "?" || e.Y != "?" {
			continue
		}
		entry := UntrackedEntry{Path: e.Path, Dir: isDirPath(e.Path)}
		if entry.Dir {
			entry.Diff.Note = "untracked directory"
			fd.UntrackedEntries = append(fd.UntrackedEntries, entry)
			continue
		}
		args := append([]string{"diff", "--no-color", "--no-ext-diff", "--no-index"}, r.contextArgs()...)
		args = append(args, "--", devNull, e.Path)
		text, truncated, err := r.diffOutput(ctx, true, argv(args...)...)
		entry.Diff = Diff{Text: text, Truncated: truncated}
		if err != nil && text == "" {
			entry.Diff.Note = diffFailureNote(err)
		}
		fd.UntrackedEntries = append(fd.UntrackedEntries, entry)
		if err != nil && first == nil {
			first = err
		}
	}
	return fd, first
}

func isDirPath(path string) bool {
	return strings.HasSuffix(path, "/")
}

func diffFailureNote(err error) string {
	if err == nil {
		return ""
	}
	var cmdErr *CommandError
	if errors.As(err, &cmdErr) && strings.TrimSpace(cmdErr.Result.Stderr) != "" {
		return strings.TrimRight(cmdErr.Result.Stderr, "\n")
	}
	return err.Error()
}

func (r *Repo) Worktrees(ctx context.Context) ([]Worktree, error) {
	res, err := r.run(ctx, argv("worktree", "list", "--porcelain")...)
	if err != nil {
		return nil, err
	}
	return parseWorktrees(res.Stdout, res.Truncated)
}

func (r *Repo) Branches(ctx context.Context) ([]Branch, error) {
	res, err := r.run(ctx, argv("branch", "--no-column", "--format="+branchFormat)...)
	if err != nil {
		return nil, err
	}
	return parseBranches(res.Stdout, res.Truncated)
}

func (r *Repo) Fetch(ctx context.Context) error {
	_, err := r.run(ctx, argv("fetch")...)
	return err
}

func (r *Repo) Pull(ctx context.Context) error {
	_, err := r.run(ctx, argv("pull", "--ff-only")...)
	return err
}

func (r *Repo) Push(ctx context.Context) error {
	_, err := r.run(ctx, argv("push")...)
	return err
}

func (r *Repo) SwitchBranch(ctx context.Context, name string) error {
	if name == "" {
		return ErrEmptyBranch
	}
	_, err := r.run(ctx, argv("switch", name)...)
	return err
}

func (r *Repo) CreateBranch(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return ErrEmptyBranch
	}
	_, err := r.run(ctx, argv("switch", "-c", name)...)
	return err
}

func (r *Repo) DeleteBranch(ctx context.Context, name string, force bool) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return ErrEmptyBranch
	}
	flag := "-d"
	if force {
		flag = "-D"
	}
	_, err := r.run(ctx, argv("branch", flag, name)...)
	return err
}

func (r *Repo) AddWorktree(ctx context.Context, path, branch string, create bool) error {
	path = strings.TrimSpace(path)
	branch = strings.TrimSpace(branch)
	if path == "" {
		return ErrEmptyPath
	}
	if branch == "" {
		return ErrEmptyBranch
	}
	args := []string{"worktree", "add"}
	if create {
		args = append(args, "-b", branch, path)
	} else {
		args = append(args, path, branch)
	}
	_, err := r.run(ctx, argv(args...)...)
	return err
}

func (r *Repo) RemoveWorktree(ctx context.Context, path string, force bool) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return ErrEmptyPath
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, path)
	_, err := r.run(ctx, argv(args...)...)
	return err
}

func (r *Repo) Stage(ctx context.Context, path string) error {
	if path == "" {
		return ErrEmptyPath
	}
	_, err := r.run(ctx, argv("add", "-A", "--", path)...)
	return err
}

func (r *Repo) StageAll(ctx context.Context) error {
	_, err := r.run(ctx, argv("add", "-A")...)
	return err
}

func (r *Repo) Unstage(ctx context.Context, path string) error {
	if path == "" {
		return ErrEmptyPath
	}
	_, err := r.run(ctx, argv("restore", "--staged", "--", path)...)
	if err == nil {
		return nil
	}
	return r.unstageFallback(ctx, err, path)
}

func (r *Repo) UnstageAll(ctx context.Context) error {
	_, err := r.run(ctx, argv("restore", "--staged", ".")...)
	if err == nil {
		return nil
	}
	return r.unstageFallback(ctx, err, ".")
}

func (r *Repo) unstageFallback(ctx context.Context, first error, paths ...string) error {
	if r.hasHead(ctx) {
		return first
	}
	args := append([]string{"reset", "-q", "HEAD", "--"}, paths...)
	if _, err := r.run(ctx, argv(args...)...); err != nil {
		return err
	}
	return nil
}

func (r *Repo) hasHead(ctx context.Context) bool {
	_, err := r.run(ctx, argv("rev-parse", "--verify", "--quiet", "HEAD")...)
	return err == nil
}

func (r *Repo) Commit(ctx context.Context, message string) error {
	message = strings.TrimSpace(message)
	if message == "" {
		return ErrEmptyMessage
	}
	_, err := r.run(ctx, argv("commit", "-m", message)...)
	return err
}

func (r *Repo) Stash(ctx context.Context, message string) error {
	_, err := r.run(ctx, argv("stash", "push", "-m", message)...)
	return err
}

func (r *Repo) Discard(ctx context.Context, path string) error {
	if path == "" {
		return ErrEmptyPath
	}
	_, err := r.run(ctx, argv("restore", "--", path)...)
	return err
}

func (r *Repo) Log(ctx context.Context, n int) (Log, error) {
	if n <= 0 {
		n = DefaultLogLimit
	}
	res, err := r.run(ctx, argv("log", "-n", strconv.Itoa(n+1), "--no-color", "--graph", "--topo-order", "--all", "--format="+logFormat)...)
	if err != nil {
		return Log{}, err
	}
	commits, err := parseLog(res.Stdout, res.Truncated)
	if err != nil {
		return Log{}, err
	}
	truncated := res.Truncated
	if len(commits) > n {
		commits = commits[:n]
		truncated = true
	}
	return Log{Commits: commits, Truncated: truncated}, nil
}

func parseStatus(out string, truncated bool) (Status, error) {
	st := Status{Truncated: truncated}
	fields := strings.Split(out, "\x00")
	if truncated && len(fields) > 0 && fields[len(fields)-1] != "" {
		fields = fields[:len(fields)-1]
	}

	for i := 0; i < len(fields); i++ {
		field := fields[i]
		if field == "" {
			continue
		}
		if strings.HasPrefix(field, "## ") {
			parseBranch(field[len("## "):], &st)
			continue
		}
		if len(field) < 4 || field[2] != ' ' {
			return Status{}, &ParseError{What: "status", Line: field}
		}
		xy := field[:2]
		entry := Entry{X: xy[:1], Y: xy[1:], Path: field[3:]}
		if entry.X == "R" || entry.Y == "R" || entry.X == "C" || entry.Y == "C" {

			if i+1 >= len(fields) || fields[i+1] == "" {
				if truncated {
					break
				}
				return Status{}, &ParseError{What: "status", Line: field}
			}
			i++
			entry.Orig = fields[i]
		}
		st.Entries = append(st.Entries, entry)
		switch xy {
		case "??":
			st.Untracked++
		case "!!":

		default:
			st.Changed++
		}
	}
	return st, nil
}

func parseBranch(rest string, st *Status) {
	if strings.HasPrefix(rest, "No commits yet on ") {
		st.NoCommits = true
		rest = strings.TrimPrefix(rest, "No commits yet on ")
	}
	if rest == "HEAD (no branch)" {
		st.Detached = true
		st.Branch = "HEAD"
		return
	}

	name := rest
	if open := strings.Index(rest, " ["); open >= 0 {
		name = rest[:open]
		track := strings.TrimSuffix(rest[open+2:], "]")
		for part := range strings.SplitSeq(track, ",") {
			part = strings.TrimSpace(part)
			switch {
			case strings.HasPrefix(part, "ahead "):
				st.Ahead, _ = strconv.Atoi(strings.TrimPrefix(part, "ahead "))
			case strings.HasPrefix(part, "behind "):
				st.Behind, _ = strconv.Atoi(strings.TrimPrefix(part, "behind "))
			case part == "gone":
				st.UpstreamGone = true
			}
		}
	}
	if i := strings.Index(name, "..."); i >= 0 {
		st.Branch = name[:i]
		st.Upstream = name[i+3:]
	} else {
		st.Branch = name
	}
}

func parseLog(out string, truncated bool) ([]Commit, error) {
	lines := strings.Split(out, "\n")
	if truncated && len(lines) > 0 && lines[len(lines)-1] != "" {
		lines = lines[:len(lines)-1]
	}

	var commits []Commit
	for _, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		if line == "" {
			continue
		}
		graph := ""
		if i := strings.IndexByte(line, 0); i >= 0 {
			graph, line = line[:i], line[i+1:]
		} else if !strings.Contains(line, "\x1f") && strings.Trim(line, " |/\\*_.-") == "" {
			if len(commits) > 0 {
				commits[len(commits)-1].GraphAfter += line + "\n"
			}
			continue
		}
		fields := strings.SplitN(line, "\x1f", 8)
		if len(fields) != 5 && len(fields) != 8 {
			return nil, &ParseError{What: "log", Line: line}
		}
		ts, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil {
			return nil, &ParseError{What: "log", Line: line, Err: err}
		}
		commit := Commit{Hash: fields[0], Short: fields[1], Author: fields[2], Time: ts, Subject: fields[4], Graph: graph}
		if len(fields) == 8 {
			commit.Email, commit.Parents, commit.Refs, commit.Subject = fields[4], fields[5], fields[6], fields[7]
		}
		commits = append(commits, commit)
	}
	return commits, nil
}

func parseBranches(out string, truncated bool) ([]Branch, error) {
	lines := strings.Split(out, "\n")
	if truncated && len(lines) > 0 && lines[len(lines)-1] != "" {
		lines = lines[:len(lines)-1]
	}

	var branches []Branch
	for _, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, "\x00", 3)
		if len(fields) != 3 || fields[1] == "" {
			return nil, &ParseError{What: "branch", Line: line}
		}
		branches = append(branches, Branch{
			Name:     fields[1],
			Current:  strings.TrimSpace(fields[0]) == "*",
			Upstream: fields[2],
		})
	}
	return branches, nil
}

func parseWorktrees(out string, truncated bool) ([]Worktree, error) {
	if truncated {

		if i := strings.LastIndex(out, "\n\n"); i >= 0 {
			out = out[:i+2]
		} else {
			out = ""
		}
	}
	lines := strings.Split(out, "\n")

	var worktrees []Worktree
	var cur *Worktree
	flush := func() {
		if cur != nil {
			cur.Main = len(worktrees) == 0
			worktrees = append(worktrees, *cur)
			cur = nil
		}
	}
	for _, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		if line == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			path := strings.TrimPrefix(line, "worktree ")
			if path == "" {
				return nil, &ParseError{What: "worktree", Line: line}
			}
			cur = &Worktree{Path: path}
		case cur == nil:
			return nil, &ParseError{What: "worktree", Line: line}
		case strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			cur.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case line == "detached":
			cur.Detached = true
		case line == "bare":
			cur.Bare = true
		case line == "locked", strings.HasPrefix(line, "locked "):
			cur.Locked = true
		case line == "prunable", strings.HasPrefix(line, "prunable "):
			cur.Prunable = true
		default:
			return nil, &ParseError{What: "worktree", Line: line}
		}
	}
	flush()
	return worktrees, nil
}

func clamp(s string) (string, bool) {
	truncated := false
	if len(s) > maxDiffBytes {
		s = s[:maxDiffBytes]
		truncated = true
	}
	if cut, ok := cutLines(s, maxDiffLines); ok {
		s, truncated = cut, true
	}
	if truncated {
		s = trimPartialRune(s)
	}
	return s, truncated
}

func cutLines(s string, max int) (string, bool) {
	lines := 0
	for i := range len(s) {
		if s[i] != '\n' {
			continue
		}
		lines++
		if lines == max {
			if i+1 < len(s) {
				return s[:i+1], true
			}
			return s, false
		}
	}
	return s, false
}

func trimPartialRune(s string) string {
	for len(s) > 0 {
		r, size := utf8.DecodeLastRuneInString(s)
		if r != utf8.RuneError || size > 1 {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}
