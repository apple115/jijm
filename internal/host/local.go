package host

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"jijm/internal/model"
)

const (
	DefaultLogLimit = 20
	MaxLogLimit     = 200

	MaxContextLines = 100

	DiscoverDirs    = 128
	DiscoverEntries = 8192
	DiscoverDepth   = 5
)

type Target struct {
	On     string
	Env    string
	Cwd    string
	Runner GitRunner
}

type Resolver func(ctx context.Context, project ProjectRef) (Target, error)

// EnvFilesHooks allows a multi-environment host (e.g. Windows + WSL) to handle
// project file operations natively inside the project's execution environment
// without falling back to the host OS filesystem or 9P mounts.
type EnvFilesHooks struct {
	List   func(ctx context.Context, env, root, dir string) (FilesListResult, bool, error)
	Read   func(ctx context.Context, env, root, path string) (FilesReadResult, bool, error)
	Save   func(ctx context.Context, env, root, path, text, revision string) (FilesSaveResult, bool, error)
	Search func(ctx context.Context, env, root, query string, limit int) (FilesSearchResult, bool, error)
}

type LocalHost struct {
	id             string
	runner         GitRunner
	gitRepoFactory func(runner GitRunner, on, cwd string, contextLines int) GitRepo
	files          FilesRunner
	envFiles       EnvFilesHooks
	github         GitHubDeps
	gitWatch       GitWatchDeps
	terminal       TerminalConnector
	chatTerminals  ChatTerminalsBackend
	schedules      ScheduleHandler
	environments   func(context.Context) ([]model.HostEnvironment, error)
	dirListEnv     func(context.Context, string, string) (model.DirListResult, error)
	resolve        Resolver
	caps           Caps
}

func NewLocalHost(id string, runner GitRunner, resolve Resolver, caps Caps) *LocalHost {
	if caps.Version == 0 {
		caps.Version = HostAPIVersion
	}
	if caps.Domains == 0 {
		caps.Domains = DomainsAll
	}
	return &LocalHost{id: id, runner: runner, resolve: resolve, caps: caps}
}

func (h *LocalHost) WithGitRepoFactory(factory func(runner GitRunner, on, cwd string, contextLines int) GitRepo) *LocalHost {
	if h != nil {
		h.gitRepoFactory = factory
	}
	return h
}

func (h *LocalHost) WithFiles(files FilesRunner) *LocalHost {
	if h != nil {
		h.files = files
	}
	return h
}

func (h *LocalHost) WithEnvFiles(hooks EnvFilesHooks) *LocalHost {
	if h != nil {
		h.envFiles = hooks
	}
	return h
}

func (h *LocalHost) WithGitHub(deps GitHubDeps) *LocalHost {
	if h != nil {
		h.github = deps
	}
	return h
}

func (h *LocalHost) WithTerminal(terminal TerminalConnector) *LocalHost {
	if h != nil {
		h.terminal = terminal
	}
	return h
}

func (h *LocalHost) WithChatTerminals(backend ChatTerminalsBackend) *LocalHost {
	if h != nil {
		h.chatTerminals = backend
	}
	return h
}

func (h *LocalHost) WithEnvironments(
	list func(context.Context) ([]model.HostEnvironment, error),
	dirList func(context.Context, string, string) (model.DirListResult, error),
) *LocalHost {
	if h != nil {
		h.environments = list
		h.dirListEnv = dirList
	}
	return h
}

func (h *LocalHost) Environments(ctx context.Context) ([]model.HostEnvironment, error) {
	if h != nil && h.environments != nil {
		return h.environments(ctx)
	}
	return nil, nil
}

func (h *LocalHost) DirListEnv(ctx context.Context, env, path string) (model.DirListResult, error) {
	if h != nil && h.dirListEnv != nil {
		return h.dirListEnv(ctx, env, path)
	}
	return h.Files().DirList(ctx, path)
}

func (h *LocalHost) ID() string {
	if h == nil {
		return ""
	}
	return h.id
}

func (h *LocalHost) Caps() Caps {
	if h == nil {
		return Caps{}
	}
	return h.caps
}

func (h *LocalHost) Git() Git { return localGit{host: h} }

func (h *LocalHost) Files() Files { return localFiles{host: h} }

func (h *LocalHost) GitHub() GitHub { return localGitHub{host: h} }

func (h *LocalHost) Terminal() Terminal { return localTerminal{host: h} }

func (h *LocalHost) ChatTerminals() ChatTerminals { return localChatTerminals{host: h} }

func (h *LocalHost) filesTarget(ctx context.Context, project ProjectRef) (Target, error) {
	target, err := h.resolveProjectPath(ctx, project)
	if err != nil {
		return Target{}, err
	}
	if h.files == nil && strings.TrimSpace(target.On) != "" {

		return Target{}, ErrUnknownProject
	}
	return target, nil
}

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

type localGit struct {
	host *LocalHost
}

func (localGit) CanWrite() bool { return true }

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

func (g localGit) Status(ctx context.Context, project ProjectRef, repo string, limit int) (StatusResult, error) {
	target, runner, err := g.host.repoCwd(ctx, project, repo)
	if err != nil {
		return StatusResult{}, err
	}
	return gitStatusAt(ctx, g.host, project.ProjectID, runner, target.On, target.Cwd, limit), nil
}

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

func clampLogLimit(limit int) int {
	if limit <= 0 {
		return DefaultLogLimit
	}
	return min(limit, MaxLogLimit)
}

func clampContext(contextLines int) int {
	if contextLines <= 0 {
		return 0
	}
	return min(contextLines, MaxContextLines)
}

func validateEntryPath(entryPath string) error {
	if entryPath == "" {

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

func resolvedRoot(on, root string) string {
	if on == "" {
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			return filepath.Clean(resolved)
		}
	}
	return filepath.Clean(root)
}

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

func ValidateGitRepo(ctx context.Context, runner GitRunner, on, root, repo string) (string, error) {
	return validateRepo(ctx, runner, on, root, repo)
}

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
