package host

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"jijm/internal/model"
)

// The host's own bounds, shared with every caller so a local read and a
// remote read page the same way.
const (
	// DefaultLogLimit is the first page of history. Loading more adds one
	// page at a time, up to MaxLogLimit.
	DefaultLogLimit = 20
	MaxLogLimit     = 200
	// MaxContextLines is the widest unified diff context the panel offers.
	MaxContextLines = 100

	// Discovery bounds. They match the local panel's scan.
	DiscoverDirs    = 128
	DiscoverEntries = 8192
	DiscoverDepth   = 5
)

// Target is what a ProjectRef resolves to on one machine: the machine to run
// on (empty is this machine) and the working tree to read. Runner overrides
// the host's own runner, so a server can resolve the machine connection on
// the UI thread before the read starts.
type Target struct {
	On     string
	Cwd    string
	Runner GitRunner
}

// Resolver turns a ProjectRef into one machine and path. The app resolves a
// project id on its UI thread; a target that already carries Cwd needs no
// lookup.
type Resolver func(ctx context.Context, project ProjectRef) (Target, error)

// LocalHost is the implementation this machine uses for local targets and
// the one the host process registers on the wire. It runs the same commands
// the desktop panel always ran.
type LocalHost struct {
	id             string
	runner         GitRunner
	gitRepoFactory func(runner GitRunner, on, cwd string, contextLines int) GitRepo
	files          FilesRunner
	github         GitHubDeps
	gitWatch       GitWatchDeps
	terminal       TerminalConnector
	chatTerminals  ChatTerminalsBackend
	schedules      ScheduleHandler
	resolve        Resolver
	caps           Caps
}

// NewLocalHost builds a host. A nil runner means every resolver call must
// return one; a nil resolver reads ProjectRef.Cwd directly. Zero caps mean
// this build's version and every domain it implements.
func NewLocalHost(id string, runner GitRunner, resolve Resolver, caps Caps) *LocalHost {
	if caps.Version == 0 {
		caps.Version = HostAPIVersion
	}
	if caps.Domains == 0 {
		caps.Domains = DomainsAll
	}
	return &LocalHost{id: id, runner: runner, resolve: resolve, caps: caps}
}

// WithGitRepoFactory gives the host its working-tree builder. Composition
// roots inject the internal/git implementation; without one Git reads
// report the no-runner error.
func (h *LocalHost) WithGitRepoFactory(factory func(runner GitRunner, on, cwd string, contextLines int) GitRepo) *LocalHost {
	if h != nil {
		h.gitRepoFactory = factory
	}
	return h
}

// WithFiles gives the host a machine.exec runner for its Files domain. The
// desktop Files tab supplies one, so its reads run on the target machine
// exactly as they always have; a server-side host leaves it nil and reads its
// own disk.
func (h *LocalHost) WithFiles(files FilesRunner) *LocalHost {
	if h != nil {
		h.files = files
	}
	return h
}

// WithGitHub gives the host the machine its GitHub reads run on. The desktop
// tab and the server both pass this host's own resolution.
func (h *LocalHost) WithGitHub(deps GitHubDeps) *LocalHost {
	if h != nil {
		h.github = deps
	}
	return h
}

// WithTerminal gives the host the app's terminal: the personal shell of this
// machine and the hc attach path its panels already use. A server-side host
// leaves it unset and answers ErrNotReady.
func (h *LocalHost) WithTerminal(terminal TerminalConnector) *LocalHost {
	if h != nil {
		h.terminal = terminal
	}
	return h
}

// WithChatTerminals gives the host its chat-scoped terminal backend.
func (h *LocalHost) WithChatTerminals(backend ChatTerminalsBackend) *LocalHost {
	if h != nil {
		h.chatTerminals = backend
	}
	return h
}

// ID names the host for display.
func (h *LocalHost) ID() string {
	if h == nil {
		return ""
	}
	return h.id
}

// Caps reports this host's interface version and domains.
func (h *LocalHost) Caps() Caps {
	if h == nil {
		return Caps{}
	}
	return h.caps
}

// Git returns the Git domain.
func (h *LocalHost) Git() Git { return localGit{host: h} }

// Files returns the Files domain.
func (h *LocalHost) Files() Files { return localFiles{host: h} }

// GitHub returns the GitHub domain.
func (h *LocalHost) GitHub() GitHub { return localGitHub{host: h} }

// Terminal returns the Terminal domain.
func (h *LocalHost) Terminal() Terminal { return localTerminal{host: h} }

// ChatTerminals returns the chat-scoped terminal domain.
func (h *LocalHost) ChatTerminals() ChatTerminals { return localChatTerminals{host: h} }

// filesTarget resolves one Files read's machine and root. It does not require
// a Git runner: the Files domain answers with its own runner or this process's
// filesystem, and only this machine can answer without one.
func (h *LocalHost) filesTarget(ctx context.Context, project ProjectRef) (Target, error) {
	target, err := h.resolveProjectPath(ctx, project)
	if err != nil {
		return Target{}, err
	}
	if h.files == nil && strings.TrimSpace(target.On) != "" {
		// Without a runner this host can only read its own disk, so a project
		// on another machine is not one it serves.
		return Target{}, ErrUnknownProject
	}
	return target, nil
}

// githubTarget resolves one GitHub read's machine and project path. A named
// repository is checked by the snapshot after the host's git resolution, so a
// missing git is reported as such instead of as a bad repository.
func (h *LocalHost) githubTarget(ctx context.Context, project ProjectRef) (Target, error) {
	return h.resolveProjectPath(ctx, project)
}

func (h *LocalHost) resolveProjectPath(ctx context.Context, project ProjectRef) (Target, error) {
	var target Target
	var err error
	if h.resolve != nil {
		target, err = h.resolve(ctx, project)
		if err != nil {
			return Target{}, err
		}
	} else {
		target = Target{On: project.Machine, Cwd: project.Cwd}
	}
	if strings.TrimSpace(target.Cwd) == "" {
		return Target{}, ErrUnknownProject
	}
	return target, nil
}

// target resolves one read's machine and path, and picks the runner.
func (h *LocalHost) target(ctx context.Context, project ProjectRef) (Target, GitRunner, error) {
	var target Target
	var err error
	if h.resolve != nil {
		target, err = h.resolve(ctx, project)
		if err != nil {
			return Target{}, nil, err
		}
	} else {
		target = Target{On: project.Machine, Cwd: project.Cwd}
	}
	runner := target.Runner
	if runner == nil {
		runner = h.runner
	}
	if runner == nil {
		return Target{}, nil, ErrNotReady
	}
	return target, runner, nil
}

// repoCwd resolves the repository a read targets. An empty repo keeps the
// project path; a named repository must be an absolute path under the project
// root that Git itself reports as the worktree toplevel.
func (h *LocalHost) repoCwd(ctx context.Context, project ProjectRef, repo string) (Target, GitRunner, error) {
	target, runner, err := h.target(ctx, project)
	if err != nil {
		return Target{}, nil, err
	}
	if repo == "" {
		return target, runner, nil
	}
	cwd, err := validateRepo(ctx, runner, target.On, target.Cwd, repo)
	if err != nil {
		return Target{}, nil, err
	}
	target.Cwd = cwd
	return target, runner, nil
}

// localGit implements Git against this machine's git binary.
type localGit struct {
	host *LocalHost
}

// CanWrite reports that this machine's repositories are writable.
func (localGit) CanWrite() bool { return true }

// Repos discovers the Git repositories one project contains. The project may
// be a repository or a container of several; Root is the resolved project
// path and Paths are the repository roots at or under it, sorted.
func (g localGit) Repos(ctx context.Context, project ProjectRef) (ReposResult, error) {
	target, runner, err := g.host.target(ctx, project)
	if err != nil {
		return ReposResult{}, err
	}
	root := resolvedRoot(target.On, target.Cwd)
	paths, limited, errText := DiscoverGitRepositories(ctx, runner, target.On, root)
	kept := make([]string, 0, len(paths))
	for _, path := range paths {
		if pathWithin(root, path) {
			kept = append(kept, path)
		}
	}
	return ReposResult{
		ProjectID: project.ProjectID,
		Root:      root,
		Paths:     kept,
		Limited:   limited,
		Error:     errText,
	}, nil
}

// Status reads one project's working-tree state: status, the diffstat and one
// page of commits. A failed command's text goes to Error while the other
// sections still fill, mirroring the Git panel.
func (g localGit) Status(ctx context.Context, project ProjectRef, repo string, limit int) (StatusResult, error) {
	target, runner, err := g.host.repoCwd(ctx, project, repo)
	if err != nil {
		return StatusResult{}, err
	}
	return gitStatusAt(ctx, g.host, project.ProjectID, runner, target.On, target.Cwd, limit), nil
}

// Worktrees lists every worktree of the repository, the main one first. It is
// best effort: a failed command's text goes to Error and the list stays
// empty.
func (g localGit) Worktrees(ctx context.Context, project ProjectRef, repo string) (WorktreesResult, error) {
	target, runner, err := g.host.repoCwd(ctx, project, repo)
	if err != nil {
		return WorktreesResult{}, err
	}
	result := WorktreesResult{ProjectID: project.ProjectID, Worktrees: []Worktree{}}
	worktrees, err := g.host.gitRepo(runner, target.On, target.Cwd, 0).Worktrees(ctx)
	if err != nil {
		result.Error = err.Error()
		return result, nil
	}
	if len(worktrees) > 0 {
		result.Worktrees = worktrees
	}
	return result, nil
}

// Branches lists every local branch, the current one marked. It is best
// effort like Worktrees.
func (g localGit) Branches(ctx context.Context, project ProjectRef, repo string) (BranchesResult, error) {
	target, runner, err := g.host.repoCwd(ctx, project, repo)
	if err != nil {
		return BranchesResult{}, err
	}
	result := BranchesResult{ProjectID: project.ProjectID, Branches: []Branch{}}
	branches, err := g.host.gitRepo(runner, target.On, target.Cwd, 0).Branches(ctx)
	if err != nil {
		result.Error = err.Error()
		return result, nil
	}
	if len(branches) > 0 {
		result.Branches = branches
	}
	return result, nil
}

// FileDiff reads one status entry's patch, split into its staged and
// working-tree parts like the Git panel.
// Stashes lists this machine's stash entries for one repository.
func (g localGit) Stashes(ctx context.Context, project ProjectRef, repo string) ([]Stash, error) {
	target, runner, err := g.host.repoCwd(ctx, project, repo)
	if err != nil {
		return nil, err
	}
	stashes, err := g.host.gitRepo(runner, target.On, target.Cwd, 0).Stashes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Stash, 0, len(stashes))
	for _, stash := range stashes {
		out = append(out, Stash{Ref: stash.Ref, Message: stash.Message, TimeMS: stash.Time * 1000})
	}
	return out, nil
}

// LogSearch searches this machine's whole history, not one loaded page.
func (g localGit) LogSearch(ctx context.Context, project ProjectRef, repo string, q LogQuery) ([]CommitSummary, error) {
	target, runner, err := g.host.repoCwd(ctx, project, repo)
	if err != nil {
		return nil, err
	}
	log, err := g.host.gitRepo(runner, target.On, target.Cwd, 0).LogSearch(ctx, model.GitLogQuery{
		Text: q.Text, Author: q.Author, Limit: q.Limit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]CommitSummary, 0, len(log.Commits))
	for _, commit := range log.Commits {
		out = append(out, CommitSummary{
			Hash: commit.Hash, Short: commit.Short, Subject: commit.Subject,
			Author: commit.Author, Email: commit.Email, Parents: commit.Parents, Refs: commit.Refs,
			TimeMS: commit.Time * 1000,
		})
	}
	return out, nil
}

func (g localGit) FileDiff(ctx context.Context, project ProjectRef, repo string, entry Entry, contextLines int) (FileDiffResult, error) {
	// A wire-supplied entry names paths git will read. Validate them before
	// any command runs, so an untracked entry cannot turn git diff --no-index
	// into a read of an arbitrary file outside the worktree.
	if err := validateEntryPath(entry.Path); err != nil {
		return FileDiffResult{}, err
	}
	if entry.Orig != "" {
		if err := validateEntryPath(entry.Orig); err != nil {
			return FileDiffResult{}, err
		}
	}
	target, runner, err := g.host.repoCwd(ctx, project, repo)
	if err != nil {
		return FileDiffResult{}, err
	}
	working := g.host.gitRepo(runner, target.On, target.Cwd, clampContext(contextLines))
	fd, diffErr := working.FileDiff(ctx, entry)
	result := fileDiffResult(fd)
	if diffErr != nil {
		result.Error = diffErr.Error()
	}
	return result, nil
}

// CommitDiff reads one commit's patch. A failed read keeps git's stderr in
// Error, as git.diff does for a file.
func (g localGit) CommitDiff(ctx context.Context, project ProjectRef, repo, hash string, contextLines int) (DiffResult, error) {
	target, runner, err := g.host.repoCwd(ctx, project, repo)
	if err != nil {
		return DiffResult{}, err
	}
	working := g.host.gitRepo(runner, target.On, target.Cwd, clampContext(contextLines))
	d, diffErr := working.CommitDiff(ctx, hash)
	result := DiffResult{Text: d.Text, Truncated: d.Truncated, Note: d.Note}
	if diffErr != nil {
		result.Error = diffErr.Error()
	}
	return result, nil
}

// WorktreeDiff reads the whole working tree's patch, the staged and unstaged
// parts plus every untracked file.
func (g localGit) WorktreeDiff(ctx context.Context, project ProjectRef, repo string, contextLines int) (FileDiffResult, error) {
	target, runner, err := g.host.repoCwd(ctx, project, repo)
	if err != nil {
		return FileDiffResult{}, err
	}
	working := g.host.gitRepo(runner, target.On, target.Cwd, clampContext(contextLines))
	fd, diffErr := working.WorktreeDiff(ctx)
	result := fileDiffResult(fd)
	if diffErr != nil {
		result.Error = diffErr.Error()
	}
	return result, nil
}

// fileDiffResult maps one git.FileDiff onto the host shape.
func fileDiffResult(fd model.FileDiff) FileDiffResult {
	return FileDiffResult{
		Path:             fd.Path,
		Untracked:        fd.Untracked,
		Staged:           fd.Staged,
		Work:             fd.Work,
		UntrackedEntries: append([]UntrackedEntry(nil), fd.UntrackedEntries...),
		Truncated:        fd.Truncated,
	}
}

// gitStatusAt is the status read shared by the project root and one
// repository target.
func gitStatusAt(ctx context.Context, h *LocalHost, projectID string, runner GitRunner, on, cwd string, limit int) StatusResult {
	working := h.gitRepo(runner, on, cwd, 0)
	result := StatusResult{
		ProjectID: projectID,
		Entries:   []Entry{},
		Log:       []CommitSummary{},
	}
	var first error
	if status, statusErr := working.Status(ctx); statusErr != nil {
		first = statusErr
	} else {
		result.Branch = status.Branch
		result.Upstream = status.Upstream
		result.UpstreamGone = status.UpstreamGone
		result.Detached = status.Detached
		result.NoCommits = status.NoCommits
		result.Ahead = status.Ahead
		result.Behind = status.Behind
		result.Changed = status.Changed
		result.Untracked = status.Untracked
		result.Truncated = status.Truncated
		if len(status.Entries) > 0 {
			result.Entries = status.Entries
			FoldStatusEntries(ctx, working, result.Entries)
		}
	}
	if stat, statErr := working.DiffStat(ctx); statErr != nil {
		if first == nil {
			first = statErr
		}
	} else {
		result.Stat = stat
	}
	if log, logErr := working.Log(ctx, clampLogLimit(limit)); logErr != nil {
		if first == nil {
			first = logErr
		}
	} else {
		// The history's own cut is reported separately: a truncated status
		// must not make the history banner claim the log was cut, and vice
		// versa.
		result.LogTruncated = log.Truncated
		for _, commit := range log.Commits {
			result.Log = append(result.Log, CommitSummary{
				Hash:    commit.Hash,
				Short:   commit.Short,
				Subject: commit.Subject,
				Author:  commit.Author,
				Email:   commit.Email,
				Parents: commit.Parents,
				Refs:    commit.Refs,
				TimeMS:  commit.Time * 1000,
			})
		}
	}
	if first != nil {
		result.Error = first.Error()
	}
	return result
}

// FoldStatusEntries marks each changed path whose .gitattributes keeps its
// patch folded. It is display metadata, so a failed attribute read leaves the
// rows unmarked instead of becoming the status error.
func FoldStatusEntries(ctx context.Context, repo GitRepo, entries []Entry) {
	paths := make([]string, 0, len(entries)*2)
	for _, entry := range entries {
		paths = append(paths, entry.Path)
		if entry.Orig != "" {
			paths = append(paths, entry.Orig)
		}
	}
	marks, err := repo.FoldMarks(ctx, paths)
	if err != nil {
		return
	}
	for i := range entries {
		if mark := marks[entries[i].Path]; mark != "" {
			entries[i].Fold = mark
		} else if entries[i].Orig != "" {
			entries[i].Fold = marks[entries[i].Orig]
		}
	}
}

// clampLogLimit keeps a requested history page inside the panel's own bounds:
// a missing limit is the default first page, and no request outgrows the cap.
func clampLogLimit(limit int) int {
	if limit <= 0 {
		return DefaultLogLimit
	}
	return min(limit, MaxLogLimit)
}

// clampContext keeps a requested patch context height inside the panel's own
// choices, so a host never passes an unbounded --unified value through.
func clampContext(contextLines int) int {
	if contextLines <= 0 {
		return 0
	}
	return min(contextLines, MaxContextLines)
}

// validateEntryPath refuses a status entry path that git must not receive:
// an absolute path, a NUL byte, or anything that is not a clean, local,
// repository-relative path. Git names an untracked directory with a trailing
// slash, so that one form is accepted after trimming the separator.
func validateEntryPath(entryPath string) error {
	if entryPath == "" {
		// An empty path is the panel's "nothing selected" read; git's own
		// empty-path behavior stays unchanged.
		return nil
	}
	if strings.IndexByte(entryPath, 0) >= 0 {
		return fmt.Errorf("%w: path contains a NUL byte", ErrGitPathInvalid)
	}
	trimmed := strings.TrimSuffix(entryPath, "/")
	if trimmed == "" || trimmed == "." {
		return fmt.Errorf("%w: %q is not a file path", ErrGitPathInvalid, entryPath)
	}
	if filepath.IsAbs(entryPath) || strings.HasPrefix(entryPath, "/") {
		return fmt.Errorf("%w: %q is absolute", ErrGitPathInvalid, entryPath)
	}
	if !filepath.IsLocal(trimmed) || filepath.Clean(trimmed) != trimmed {
		return fmt.Errorf("%w: %q is not a clean repository path", ErrGitPathInvalid, entryPath)
	}
	return nil
}

// resolvedRoot canonicalizes a local project root the way Git reports a
// repository's toplevel. A path on another machine, or one that cannot be
// resolved here, keeps its cleaned configured form.
func resolvedRoot(on, root string) string {
	if on == "" {
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			return filepath.Clean(resolved)
		}
	}
	return filepath.Clean(root)
}

// PathWithin reports whether child is root or below it. Both paths are
// absolute paths on the target machine.
func PathWithin(root, child string) bool {
	if root == "" || child == "" {
		return false
	}
	root = filepath.Clean(root)
	child = filepath.Clean(child)
	if root == child {
		return true
	}
	if root == string(filepath.Separator) {
		return strings.HasPrefix(child, root)
	}
	return strings.HasPrefix(child, root+string(filepath.Separator))
}

func pathWithin(root, child string) bool {
	return PathWithin(root, child)
}

// ValidateGitRepo checks one requested repository against a project root and
// returns its cleaned path. It is the app's exported adapter for callers that
// still resolve a repository themselves (the GitHub read).
func ValidateGitRepo(ctx context.Context, runner GitRunner, on, root, repo string) (string, error) {
	return validateRepo(ctx, runner, on, root, repo)
}

// validateRepo checks one requested repository against the project the host
// serves. The path must be absolute and stay under the project root, and Git
// itself must name it as the worktree toplevel; a subdirectory of a
// repository is not a repository target.
func validateRepo(ctx context.Context, runner GitRunner, on, root, repo string) (string, error) {
	if !filepath.IsAbs(repo) {
		return "", fmt.Errorf("%w: repository path %q is not absolute", ErrGitRepoInvalid, repo)
	}
	repo = filepath.Clean(repo)
	root = resolvedRoot(on, root)
	rel, err := filepath.Rel(root, repo)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: repository %q is outside project %q", ErrGitRepoInvalid, repo, root)
	}
	res, err := runner.Exec(ctx, on, repo, []string{"git", "rev-parse", "--show-toplevel"})
	if err != nil {
		return "", err
	}
	top := filepath.Clean(strings.TrimSuffix(res.Stdout, "\n"))
	if res.Code != 0 || res.Truncated || top == "." || top != repo {
		return "", fmt.Errorf("%w: %q is not a repository root", ErrGitRepoInvalid, repo)
	}
	return repo, nil
}

// DiscoverGitRepositories walks one project for Git repositories. Plain
// ls -p does not follow directory symlinks. Queue, depth, entry count and
// time are bounded; the caller reports a bound hit as Limited.
func DiscoverGitRepositories(ctx context.Context, runner GitRunner, on, root string) ([]string, bool, string) {
	if runner == nil {
		return nil, false, model.ErrGitNoRunner.Error()
	}
	var paths []string
	errText := ""
	limited := false
	seen := map[string]bool{}
	add := func(dir string) {
		res, err := runner.Exec(ctx, on, dir, []string{"git", "rev-parse", "--show-toplevel"})
		top := strings.TrimSuffix(res.Stdout, "\n")
		if err == nil && res.Code == 0 && !res.Truncated && top != "" && !seen[top] {
			seen[top] = true
			paths = append(paths, top)
		}
	}
	add(root)
	type directory struct {
		path  string
		depth int
	}
	queue := []directory{{root, 0}}
	visited, entriesSeen := 0, 0
	for len(queue) > 0 {
		if ctx.Err() != nil || visited >= DiscoverDirs || entriesSeen >= DiscoverEntries {
			limited = true
			break
		}
		dir := queue[0]
		queue = queue[1:]
		visited++
		res, err := runner.Exec(ctx, on, dir.path, []string{"ls", "-1Ap", "--", dir.path})
		entries, listErr := listEntries(res, err)
		if listErr != nil {
			errText = listErr.Error()
			continue
		}
		if res.Truncated {
			limited = true
			continue
		}
		// Validate .git markers with Git itself, including linked worktree
		// .git files.
		for _, entry := range entries {
			if entry.name == ".git" {
				add(dir.path)
				break
			}
		}
		for _, entry := range entries {
			entriesSeen++
			if entriesSeen >= DiscoverEntries {
				limited = true
				break
			}
			if !entry.dir || skipDiscoveryDir(entry.name) {
				continue
			}
			if dir.depth >= DiscoverDepth || visited+len(queue) >= DiscoverDirs {
				limited = true
				continue
			}
			queue = append(queue, directory{filepath.Join(dir.path, entry.name), dir.depth + 1})
		}
	}
	sort.Strings(paths)
	return paths, limited, errText
}

type listedEntry struct {
	name string
	dir  bool
}

// listEntries decodes one ls -1Ap listing. Its error texts are the ones the
// panel has always shown for a failed directory read.
func listEntries(result model.GitResult, err error) ([]listedEntry, error) {
	if err != nil {
		return nil, err
	}
	if result.TimedOut {
		return nil, fmt.Errorf("列出目录超时")
	}
	if result.Code != 0 {
		if msg := strings.TrimSpace(result.Stderr); msg != "" {
			return nil, fmt.Errorf("ls 退出 %d: %s", result.Code, msg)
		}
		return nil, fmt.Errorf("ls 退出 %d", result.Code)
	}
	entries := make([]listedEntry, 0, strings.Count(result.Stdout, "\n")+1)
	for _, line := range strings.Split(result.Stdout, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		dir := strings.HasSuffix(line, "/")
		name := strings.TrimSuffix(line, "/")
		if name == "" {
			continue
		}
		entries = append(entries, listedEntry{name: name, dir: dir})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })
	return entries, nil
}

func skipDiscoveryDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "node_modules", "vendor", "target", "build", "dist", "coverage", "__pycache__":
		return true
	}
	return false
}
