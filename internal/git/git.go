// Package git is the Git data layer behind the M3 panel.
//
// It runs git through a Runner, parses the machine-readable output, and
// returns plain values. Reads are the default; SwitchBranch and the write
// methods below are the panel's explicit actions on the working tree.
// Nothing here imports the UI or package hc, and no command is handed to a
// shell: every invocation is an argv slice.
package git

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Runner executes one command on a machine and returns its decoded output.
// An empty on means the local machine. Implementations decode stdout and
// stderr from the hc wire format; this package only sees strings.
type Runner interface {
	Exec(ctx context.Context, on, cwd string, argv []string) (Result, error)
}

// Result is one command's outcome. Truncated reports that the runner cut
// the stream; the limits this package applies are reported separately.
type Result struct {
	Stdout    string
	Stderr    string
	Code      int
	TimedOut  bool
	Truncated bool
}

// Repo is one working tree to read from.
type Repo struct {
	Runner Runner
	On     string // machine address; empty is local
	Cwd    string
	// ContextLines is the unified diff context height passed as
	// --unified. Zero leaves git's default of three lines.
	ContextLines int
}

// New returns a Repo for one working tree.
func New(r Runner, on, cwd string) *Repo {
	return &Repo{Runner: r, On: on, Cwd: cwd}
}

// ErrNoRunner is returned when a Repo has no Runner.
var ErrNoRunner = errors.New("git: no runner")

// ErrEmptyCommit is returned when CommitDiff is asked for no commit.
var ErrEmptyCommit = errors.New("git: empty commit hash")

// ErrEmptyBranch is returned when SwitchBranch is asked for no branch.
var ErrEmptyBranch = errors.New("git: empty branch name")

// ErrEmptyPath is returned when a write is asked for no path.
var ErrEmptyPath = errors.New("git: empty path")

// ErrEmptyMessage is returned when Commit is asked for no message.
var ErrEmptyMessage = errors.New("git: empty commit message")

// CommandError reports a command that did not finish with exit code 0.
// Result keeps the raw outcome, including partial output and Truncated.
type CommandError struct {
	Argv   []string
	Result Result
	Err    error // transport or context failure, if any
}

// Error returns git's stderr verbatim when there is any. It never invents a
// diagnostic for a failed command.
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

// Unwrap returns the transport or context failure, if there was one.
func (e *CommandError) Unwrap() error { return e.Err }

// ParseError reports output that does not match the format git promises.
type ParseError struct {
	What string // command, for example "status"
	Line string
	Err  error
}

func (e *ParseError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("git: parse %s %q: %v", e.What, e.Line, e.Err)
	}
	return fmt.Sprintf("git: parse %s %q: unexpected format", e.What, e.Line)
}

// Unwrap returns the underlying conversion error, if any.
func (e *ParseError) Unwrap() error { return e.Err }

// Status is the result of git status --porcelain=v1 -b.
type Status struct {
	Branch       string
	Upstream     string
	UpstreamGone bool // the configured upstream branch was deleted
	Detached     bool
	NoCommits    bool // an unborn branch
	Ahead        int
	Behind       int
	Entries      []Entry
	Changed      int // tracked modifications, including renames
	Untracked    int
	Truncated    bool // the runner cut the output
}

// Entry is one porcelain v1 line.
type Entry struct {
	X    string `json:"x"` // index status, one character
	Y    string `json:"y"` // working-tree status, one character
	Path string `json:"path"`
	Orig string `json:"orig,omitempty"` // previous path for a rename or copy, otherwise empty
}

// Diff is a unified diff or a diff --stat summary.
type Diff struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"` // cut by the runner or by this package's output limit
	// Note explains an empty Text that still has something to say, as an
	// untracked directory git cannot diff.
	Note string `json:"note,omitempty"`
}

// FileDiff is one status entry's unified diff, split by where the change
// is. Staged holds what git diff --cached prints, Work what the working
// tree has on top of it. An untracked file has no index part: Staged
// holds git diff --no-index /dev/null output and Untracked is true. An
// untracked directory, which git cannot diff, fills Staged.Note instead.
// Empty texts mean that part has no change.
type FileDiff struct {
	Path      string `json:"path"`
	Untracked bool   `json:"untracked,omitempty"`
	Staged    Diff   `json:"staged"`
	Work      Diff   `json:"work"`
	// UntrackedEntries are the untracked paths a whole-working-tree read
	// found, in status order. A whole-tree read has no Path of its own, so
	// each entry's patch lives here rather than in Staged or Work.
	UntrackedEntries []UntrackedEntry `json:"untracked_entries,omitempty"`
	// Truncated says a transport or caller cut the whole result, not one
	// section's text. A panel shows a quiet "not every change is shown" note.
	Truncated bool `json:"truncated,omitempty"`
}

// UntrackedEntry is one untracked path of a whole-working-tree read. A
// directory has no patch: Dir is true and Diff.Note says why.
type UntrackedEntry struct {
	Path string `json:"path"`
	Dir  bool   `json:"dir,omitempty"`
	Diff Diff   `json:"diff"`
}

// Worktree is one entry of git worktree list --porcelain. Main marks the
// first one, which is the worktree a clone starts with.
type Worktree struct {
	Path     string `json:"path"`
	Head     string `json:"head,omitempty"`
	Branch   string `json:"branch,omitempty"` // the checked-out branch, without refs/heads/
	Detached bool   `json:"detached,omitempty"`
	Bare     bool   `json:"bare,omitempty"`
	Locked   bool   `json:"locked,omitempty"`
	Prunable bool   `json:"prunable,omitempty"`
	Main     bool   `json:"main,omitempty"`
}

// Branch is one local branch of git branch --format. Current marks the
// branch HEAD is on; Upstream is its short upstream name, empty when the
// branch tracks nothing.
type Branch struct {
	Name     string `json:"name"`
	Current  bool   `json:"current,omitempty"`
	Upstream string `json:"upstream,omitempty"`
}

// Commit is one line of the custom git log format.
type Commit struct {
	Hash       string
	Short      string
	Author     string
	Time       int64 // author time, Unix seconds
	Subject    string
	Email      string // raw author email from %ae, not a hosting-service identity
	Parents    string // space-separated full parent hashes from %P
	Refs       string
	Graph      string // git's graph prefix for this commit
	GraphAfter string // git's connecting lines before the next commit
}

// Log is a page of history, newest first.
type Log struct {
	Commits   []Commit
	Truncated bool // the runner cut the output
}

// DefaultLogLimit is used when Log is called with n <= 0.
const DefaultLogLimit = 20

const (
	maxDiffBytes = 1 << 20 // 1 MiB
	maxDiffLines = 2000
	logFormat    = "%x00%H%x1f%h%x1f%an%x1f%at%x1f%ae%x1f%P%x1f%D%x1f%s"
	// branchFormat separates one branch's fields with NUL, which ref-filter
	// writes for %00. A branch name never holds a NUL or a newline, so the
	// records stay unambiguous; each one still ends with git's newline.
	branchFormat = "%(HEAD)%00%(refname:short)%00%(upstream:short)"
	// devNull is the empty side of an untracked file's diff.
	devNull = "/dev/null"
)

// argv builds one invocation. --no-pager is a global git option and is
// always safe, reads and writes alike. --no-color is not: git status rejects
// it, so color is disabled with the global color.ui override, which covers
// every subcommand. core.quotePath=false keeps non-ASCII paths readable;
// status -z is never quoted, but log paths and other commands follow the
// setting.
func argv(args ...string) []string {
	out := make([]string, 0, 6+len(args))
	out = append(out, "git", "--no-pager",
		"-c", "color.ui=false",
		"-c", "core.quotePath=false")
	return append(out, args...)
}

// run executes one command and turns a non-zero exit or a timeout into a
// CommandError. Truncated output is not an error; callers expose it.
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

// Status reads the branch header and every porcelain v1 entry. -z keeps
// paths raw and makes renames unambiguous: "XY new\0old\0".
func (r *Repo) Status(ctx context.Context) (Status, error) {
	res, err := r.run(ctx, argv("status", "--porcelain=v1", "-z", "-b")...)
	if err != nil {
		return Status{}, err
	}
	return parseStatus(res.Stdout, res.Truncated)
}

// contextArgs is the --unified flag for the configured context height. A
// non-positive ContextLines keeps git's default of three lines.
func (r *Repo) contextArgs() []string {
	if r == nil || r.ContextLines <= 0 {
		return nil
	}
	return []string{"--unified=" + strconv.Itoa(r.ContextLines)}
}

// Diff reads the unstaged unified diff, capped at maxDiffBytes and
// maxDiffLines.
func (r *Repo) Diff(ctx context.Context) (Diff, error) {
	args := append([]string{"diff", "--no-color"}, r.contextArgs()...)
	res, err := r.run(ctx, argv(args...)...)
	if err != nil {
		return Diff{}, err
	}
	text, cut := clamp(res.Stdout)
	return Diff{Text: text, Truncated: res.Truncated || cut}, nil
}

// DiffStat reads the unstaged diff summary, with the same output cap.
func (r *Repo) DiffStat(ctx context.Context) (Diff, error) {
	res, err := r.run(ctx, argv("diff", "--stat", "--no-color")...)
	if err != nil {
		return Diff{}, err
	}
	text, cut := clamp(res.Stdout)
	return Diff{Text: text, Truncated: res.Truncated || cut}, nil
}

// CommitDiff reads one commit's patch, with the same output cap as Diff.
// The patch is the commit against its first parent, so a merge commit shows
// the changes it brought in; git show prints nothing for a merge by default.
// A root commit has no parent, so when the parent diff fails the patch is
// read with git show --root. The hash is an argv element, never shell text.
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

// FileDiff reads one status entry's patch. Tracked files get the staged
// part when the index changed and the working-tree part when the working
// tree did, so a file changed in both shows both. An untracked file is
// shown as an addition with git diff --no-index, whose exit code 1 means
// the files differ and is not an error. The first command error is
// returned with whatever parts did load.
func (r *Repo) FileDiff(ctx context.Context, e Entry) (FileDiff, error) {
	fd := FileDiff{Path: e.Path}
	if e.Path == "" {
		return fd, nil
	}
	if e.X == "?" && e.Y == "?" {
		fd.Untracked = true
		if isDirPath(e.Path) {
			// git diff --no-index cannot read a directory against /dev/null;
			// say so instead of showing the empty output its exit 1 allows.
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

// diffPaths is the pathspec for one entry's patch. A rename or copy needs
// both names: given only the new one, git has no old blob to compare
// against and prints the whole file as an addition. Every path stays its
// own argv element after "--", so a name starting with "-" is still read
// as a path.
func diffPaths(e Entry) []string {
	if e.Orig != "" {
		return []string{e.Orig, e.Path}
	}
	return []string{e.Path}
}

// diffOutput runs one patch command and clamps its text. allowOne accepts
// exit code 1, which --no-index uses for "the files differ".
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

// WorktreeDiff reads every change in the working tree: the index against
// HEAD in Staged, then the working tree against the index in Work, then
// each untracked path in UntrackedEntries, so the whole-tree row's count
// and its patch agree. It has no path and is never an untracked addition,
// so a file changed in both shows in both sections. The first command error
// is returned with whatever part did load.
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

	// Status names the untracked paths; tracked changes are already in the
	// two diffs above, so only ?? entries are read here.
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

// isDirPath reports whether a status path names a directory. git status
// marks an untracked directory with a trailing slash and lists no files
// inside it.
func isDirPath(path string) bool {
	return strings.HasSuffix(path, "/")
}

// diffFailureNote is the reason a patch command produced nothing, kept as
// a note when the result would otherwise be a blank viewer.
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

// Worktrees reads the repository's worktrees, the one the Repo points at
// and every linked one. The first entry, git's own order, is the main
// worktree.
func (r *Repo) Worktrees(ctx context.Context) ([]Worktree, error) {
	res, err := r.run(ctx, argv("worktree", "list", "--porcelain")...)
	if err != nil {
		return nil, err
	}
	return parseWorktrees(res.Stdout, res.Truncated)
}

// Branches reads the local branches in git's refname order. --no-column
// keeps a user's column.ui setting from putting several branches on one
// line; the fields of one branch are NUL separated, so a name or an
// upstream never needs quoting.
func (r *Repo) Branches(ctx context.Context) ([]Branch, error) {
	res, err := r.run(ctx, argv("branch", "--no-column", "--format="+branchFormat)...)
	if err != nil {
		return nil, err
	}
	return parseBranches(res.Stdout, res.Truncated)
}

// Fetch updates the remote-tracking refs from the default remote with git
// fetch. The working tree and the checked-out branch are untouched.
func (r *Repo) Fetch(ctx context.Context) error {
	_, err := r.run(ctx, argv("fetch")...)
	return err
}

// Pull fast-forwards the current branch from its upstream with
// git pull --ff-only. A diverged branch is refused by git instead of
// leaving a merge in progress; git's stderr is returned verbatim.
func (r *Repo) Pull(ctx context.Context) error {
	_, err := r.run(ctx, argv("pull", "--ff-only")...)
	return err
}

// Push publishes the current branch to its upstream with git push. A branch
// without an upstream is refused by git itself, whose stderr is returned
// verbatim; this layer never guesses a remote or sets one.
func (r *Repo) Push(ctx context.Context) error {
	_, err := r.run(ctx, argv("push")...)
	return err
}

// SwitchBranch switches the working tree to a local branch with git switch.
// A failure is a CommandError whose Error is git's stderr verbatim.
func (r *Repo) SwitchBranch(ctx context.Context, name string) error {
	if name == "" {
		return ErrEmptyBranch
	}
	_, err := r.run(ctx, argv("switch", name)...)
	return err
}

// CreateBranch creates a local branch from HEAD and switches to it with one
// git switch -c. The name is one argv element; an empty or blank name is
// refused here rather than left to git.
func (r *Repo) CreateBranch(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return ErrEmptyBranch
	}
	_, err := r.run(ctx, argv("switch", "-c", name)...)
	return err
}

// DeleteBranch deletes a local branch with git branch -d. force uses -D,
// which drops commits no other ref holds. The name is one argv element.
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

// AddWorktree adds a worktree at path on an existing branch, or on a new
// branch from HEAD when create is set. Path and branch are each their own
// argv element.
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

// RemoveWorktree removes the worktree at path with git worktree remove.
// force discards its uncommitted changes. The path is one argv element.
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

// Stage stages one path, including its deletion, with git add -A. The path
// is one argv element after "--", so a name starting with "-" is still read
// as a path.
func (r *Repo) Stage(ctx context.Context, path string) error {
	if path == "" {
		return ErrEmptyPath
	}
	_, err := r.run(ctx, argv("add", "-A", "--", path)...)
	return err
}

// StageAll stages the whole working tree, deletions included.
func (r *Repo) StageAll(ctx context.Context) error {
	_, err := r.run(ctx, argv("add", "-A")...)
	return err
}

// Unstage unstages one path with git restore --staged. An unborn branch has
// no HEAD to restore from, so when the restore fails that way the index is
// reset against HEAD, which git allows on an empty repository.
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

// UnstageAll unstages every path with git restore --staged, with the same
// unborn-branch fallback as Unstage.
func (r *Repo) UnstageAll(ctx context.Context) error {
	_, err := r.run(ctx, argv("restore", "--staged", ".")...)
	if err == nil {
		return nil
	}
	return r.unstageFallback(ctx, err, ".")
}

// unstageFallback retries a failed restore as git reset -q HEAD when the
// repository has no commit yet. On a branch with history the restore's own
// failure is returned unchanged, so git's stderr stays the answer.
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

// hasHead reports whether HEAD resolves to a commit. An unborn branch does
// not, which git rev-parse reports with a non-zero exit and no output.
func (r *Repo) hasHead(ctx context.Context) bool {
	_, err := r.run(ctx, argv("rev-parse", "--verify", "--quiet", "HEAD")...)
	return err == nil
}

// Commit commits the staged changes with the message as one argv element.
// Surrounding whitespace is dropped, and an empty message is refused here
// rather than left to git.
func (r *Repo) Commit(ctx context.Context, message string) error {
	message = strings.TrimSpace(message)
	if message == "" {
		return ErrEmptyMessage
	}
	_, err := r.run(ctx, argv("commit", "-m", message)...)
	return err
}

// Stash pushes the tracked, uncommitted changes into the stash with the
// message as one argv element. Untracked files stay in the working tree;
// safe stash is the only form this panel offers.
func (r *Repo) Stash(ctx context.Context, message string) error {
	_, err := r.run(ctx, argv("stash", "push", "-m", message)...)
	return err
}

// Discard restores one tracked path's working-tree content from the index
// with git restore. Staged content is untouched, and the path is one argv
// element after "--".
func (r *Repo) Discard(ctx context.Context, path string) error {
	if path == "" {
		return ErrEmptyPath
	}
	_, err := r.run(ctx, argv("restore", "--", path)...)
	return err
}

// Log reads at most n commits. A non-positive n uses DefaultLogLimit.
func (r *Repo) Log(ctx context.Context, n int) (Log, error) {
	if n <= 0 {
		n = DefaultLogLimit
	}
	res, err := r.run(ctx, argv("log", "-n", strconv.Itoa(n), "--no-color", "--graph", "--topo-order", "--all", "--format="+logFormat)...)
	if err != nil {
		return Log{}, err
	}
	commits, err := parseLog(res.Stdout, res.Truncated)
	if err != nil {
		return Log{}, err
	}
	return Log{Commits: commits, Truncated: res.Truncated}, nil
}

// parseStatus reads porcelain v1 -z output. Records are NUL terminated, and
// a rename or copy carries its old path in the next NUL field. When the
// runner truncated the stream, the trailing partial unit is dropped: a
// partial path, or a rename whose old path never arrived. A truncated
// stream with no complete record is an empty status, not a parse error.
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
			// The old path is the next field. It is missing only when the
			// stream was cut between the two fields.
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
			// Ignored entries only appear with --ignored; do not count them.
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

// parseLog reads one commit per line. When the runner truncated the stream,
// the trailing line without a newline is a prefix and is dropped; the rest
// are complete records. A truncated stream with no complete line is empty,
// not a parse error.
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

// parseBranches reads branch --format output: one record per line, its
// three fields NUL separated. When the runner truncated the stream, the
// trailing line without a newline is a prefix and is dropped.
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

// parseWorktrees reads git worktree list --porcelain. A record starts with
// a "worktree <path>" line and ends with a blank line. HEAD, branch,
// detached, bare, locked and prunable follow; locked and prunable may
// carry a reason after their name. When the runner truncated the stream,
// the record after the last blank line is dropped, since it never ended
// and may be cut anywhere.
func parseWorktrees(out string, truncated bool) ([]Worktree, error) {
	if truncated {
		// git ends every record, the last one too, with a blank line. The
		// record after the last blank line was cut.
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

// clamp applies the byte and line caps to diff output and reports whether
// anything was dropped.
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

// cutLines keeps at most max complete lines. It reports true when content
// remains after the last kept line.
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

// trimPartialRune drops a UTF-8 sequence left incomplete by a byte cut.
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
