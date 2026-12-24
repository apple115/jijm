package host

import (
	"context"

	"jijm/internal/model"
)

// GitRunner runs one argv on one machine. It is the execution edge the
// Git domain needs; *git.Repo's runner and the hc-backed runners all
// satisfy it.
type GitRunner interface {
	Exec(ctx context.Context, on, cwd string, argv []string) (model.GitResult, error)
}

// GitRepo is the working-tree read/write surface the host's Git domain
// consumes. *git.Repo implements it; composition roots supply the
// factory that builds one.
type GitRepo interface {
	Status(ctx context.Context) (model.Status, error)
	DiffStat(ctx context.Context) (model.Diff, error)
	Log(ctx context.Context, n int) (model.Log, error)
	LogSearch(ctx context.Context, q model.GitLogQuery) (model.Log, error)
	FileDiff(ctx context.Context, e model.Entry) (model.FileDiff, error)
	CommitDiff(ctx context.Context, hash string) (model.Diff, error)
	WorktreeDiff(ctx context.Context) (model.FileDiff, error)
	Worktrees(ctx context.Context) ([]model.Worktree, error)
	Branches(ctx context.Context) ([]model.Branch, error)
	Stashes(ctx context.Context) ([]model.GitStash, error)
	FoldMarks(ctx context.Context, paths []string) (map[string]string, error)
	Stage(ctx context.Context, path string) error
	Unstage(ctx context.Context, path string) error
	StageAll(ctx context.Context) error
	UnstageAll(ctx context.Context) error
	Commit(ctx context.Context, message string) error
	Stash(ctx context.Context, message string) error
	StashApply(ctx context.Context, ref string) error
	StashPop(ctx context.Context, ref string) error
	StashDrop(ctx context.Context, ref string) error
	CherryPick(ctx context.Context, commit string) error
	CherryPickAbort(ctx context.Context) error
	Discard(ctx context.Context, path string) error
	SwitchBranch(ctx context.Context, name string) error
	CreateBranch(ctx context.Context, name string) error
	CreateBranchAt(ctx context.Context, name, commit string) error
	DeleteBranch(ctx context.Context, name string, force bool) error
	AddWorktree(ctx context.Context, path, branch string, create bool) error
	RemoveWorktree(ctx context.Context, path string, force bool) error
	Fetch(ctx context.Context) error
	Pull(ctx context.Context) error
	Push(ctx context.Context) error
}

// errGitRepo stands in when no factory was wired: every operation
// reports the no-runner error, preserving the unwired host's reads.
type errGitRepo struct{}

func (errGitRepo) Status(context.Context) (model.Status, error) {
	return model.Status{}, model.ErrGitNoRunner
}
func (errGitRepo) DiffStat(context.Context) (model.Diff, error) {
	return model.Diff{}, model.ErrGitNoRunner
}
func (errGitRepo) Log(context.Context, int) (model.Log, error) {
	return model.Log{}, model.ErrGitNoRunner
}
func (errGitRepo) LogSearch(context.Context, model.GitLogQuery) (model.Log, error) {
	return model.Log{}, model.ErrGitNoRunner
}
func (errGitRepo) FileDiff(context.Context, model.Entry) (model.FileDiff, error) {
	return model.FileDiff{}, model.ErrGitNoRunner
}
func (errGitRepo) CommitDiff(context.Context, string) (model.Diff, error) {
	return model.Diff{}, model.ErrGitNoRunner
}
func (errGitRepo) WorktreeDiff(context.Context) (model.FileDiff, error) {
	return model.FileDiff{}, model.ErrGitNoRunner
}
func (errGitRepo) Worktrees(context.Context) ([]model.Worktree, error) {
	return nil, model.ErrGitNoRunner
}
func (errGitRepo) Branches(context.Context) ([]model.Branch, error) {
	return nil, model.ErrGitNoRunner
}
func (errGitRepo) Stashes(context.Context) ([]model.GitStash, error) {
	return nil, model.ErrGitNoRunner
}
func (errGitRepo) FoldMarks(context.Context, []string) (map[string]string, error) {
	return nil, model.ErrGitNoRunner
}
func (errGitRepo) Stage(context.Context, string) error        { return model.ErrGitNoRunner }
func (errGitRepo) Unstage(context.Context, string) error      { return model.ErrGitNoRunner }
func (errGitRepo) StageAll(context.Context) error             { return model.ErrGitNoRunner }
func (errGitRepo) UnstageAll(context.Context) error           { return model.ErrGitNoRunner }
func (errGitRepo) Commit(context.Context, string) error       { return model.ErrGitNoRunner }
func (errGitRepo) Stash(context.Context, string) error        { return model.ErrGitNoRunner }
func (errGitRepo) StashApply(context.Context, string) error   { return model.ErrGitNoRunner }
func (errGitRepo) StashPop(context.Context, string) error     { return model.ErrGitNoRunner }
func (errGitRepo) StashDrop(context.Context, string) error    { return model.ErrGitNoRunner }
func (errGitRepo) CherryPick(context.Context, string) error   { return model.ErrGitNoRunner }
func (errGitRepo) CherryPickAbort(context.Context) error      { return model.ErrGitNoRunner }
func (errGitRepo) Discard(context.Context, string) error      { return model.ErrGitNoRunner }
func (errGitRepo) SwitchBranch(context.Context, string) error { return model.ErrGitNoRunner }
func (errGitRepo) CreateBranch(context.Context, string) error { return model.ErrGitNoRunner }
func (errGitRepo) CreateBranchAt(context.Context, string, string) error {
	return model.ErrGitNoRunner
}
func (errGitRepo) DeleteBranch(context.Context, string, bool) error {
	return model.ErrGitNoRunner
}
func (errGitRepo) AddWorktree(context.Context, string, string, bool) error {
	return model.ErrGitNoRunner
}
func (errGitRepo) RemoveWorktree(context.Context, string, bool) error {
	return model.ErrGitNoRunner
}
func (errGitRepo) Fetch(context.Context) error { return model.ErrGitNoRunner }
func (errGitRepo) Pull(context.Context) error  { return model.ErrGitNoRunner }
func (errGitRepo) Push(context.Context) error  { return model.ErrGitNoRunner }

// gitRepo builds the working-tree reader for one target through the
// wired factory, or the no-runner stub when none was wired.
func (h *LocalHost) gitRepo(runner GitRunner, on, cwd string, contextLines int) GitRepo {
	if h != nil && h.gitRepoFactory != nil {
		return h.gitRepoFactory(runner, on, cwd, contextLines)
	}
	return errGitRepo{}
}
