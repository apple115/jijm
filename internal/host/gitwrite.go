package host

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"jijm/internal/git"
)

// The Git domain's one mutation entry point. Every write the panel offers is
// one WriteOp, so the local host, the wire and a host-side implementation all
// answer the same question, and the server validates paths in one place,
// exactly as the read methods do.

// Write kind names. Each one uses only the fields its comment lists.
const (
	// WriteStage stages one repository-relative path, deletion included.
	WriteStage = "stage"
	// WriteUnstage moves one path's changes back out of the index.
	WriteUnstage = "unstage"
	// WriteStageAll stages the whole working tree.
	WriteStageAll = "stage_all"
	// WriteUnstageAll unstages every staged path.
	WriteUnstageAll = "unstage_all"
	// WriteCommit commits the index with Message.
	WriteCommit = "commit"
	// WriteStash pushes the tracked changes into the stash with Message.
	WriteStash = "stash"
	// WriteDiscard restores one path from the index.
	WriteDiscard = "discard"
	// WriteSwitchBranch switches the worktree to the branch Name.
	WriteSwitchBranch = "switch_branch"
	// WriteCreateBranch creates branch Name from HEAD and switches to it.
	WriteCreateBranch = "create_branch"
	// WriteDeleteBranch deletes branch Name; Force is git's -D.
	WriteDeleteBranch = "delete_branch"
	// WriteAddWorktree adds a worktree at Worktree on Branch, which Create
	// makes new from HEAD.
	WriteAddWorktree = "add_worktree"
	// WriteRemoveWorktree removes the worktree at Worktree; Force discards
	// its uncommitted changes.
	WriteRemoveWorktree = "remove_worktree"
	// WriteFetch updates the remote-tracking refs.
	WriteFetch = "fetch"
	// WritePull fast-forwards the current branch from its upstream.
	WritePull = "pull"
	// WritePush publishes the current branch to its upstream.
	WritePush = "push"
	// WriteStashApply applies one stash entry and keeps it in the list.
	WriteStashApply = "stash_apply"
	// WriteStashPop applies one stash entry and drops it.
	WriteStashPop = "stash_pop"
	// WriteStashDrop drops one stash entry without touching the worktree.
	WriteStashDrop = "stash_drop"
	// WriteCherryPick applies Commit onto the current branch.
	WriteCherryPick = "cherry_pick"
	// WriteCherryPickAbort abandons a conflicted cherry-pick.
	WriteCherryPickAbort = "cherry_pick_abort"
)

// WriteOp is one repository mutation. Paths are repository-relative and
// slash-separated; Worktree is absolute on the host and must stay under the
// project root, like every other path a host accepts.
type WriteOp struct {
	Kind     string `json:"kind"`
	Path     string `json:"path,omitempty"`
	Message  string `json:"message,omitempty"`
	Name     string `json:"name,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Create   bool   `json:"create,omitempty"`
	Force    bool   `json:"force,omitempty"`
	// Ref names a stash entry (stash@{n}); Commit names a commit for
	// cherry-pick or the base of a new branch.
	Ref    string `json:"ref,omitempty"`
	Commit string `json:"commit,omitempty"`
}

// WriteResult is one write's answer. Error carries git's own refusal text, as
// a status read carries a failed command's; an empty result means the command
// finished.
type WriteResult struct {
	Error string `json:"error,omitempty"`
}

// validate checks the fields one kind uses before any command runs, so an
// invalid request cannot reach git and a refused path cannot reach the disk.
func (op WriteOp) validate() error {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrGitPathInvalid, fmt.Sprintf(format, args...))
	}
	switch op.Kind {
	case WriteStage, WriteUnstage, WriteDiscard:
		if op.Path == "" {
			return invalid("path required")
		}
		return validateEntryPath(op.Path)
	case WriteStageAll, WriteUnstageAll, WriteFetch, WritePull, WritePush:
		return nil
	case WriteCommit:
		if strings.TrimSpace(op.Message) == "" {
			return invalid("commit message required")
		}
		return nil
	case WriteStash:
		return nil
	case WriteSwitchBranch, WriteDeleteBranch:
		return validateWriteBranch(op.Name)
	case WriteCreateBranch:
		if err := validateWriteBranch(op.Name); err != nil {
			return err
		}
		if strings.TrimSpace(op.Commit) != "" {
			return validateCommitHash(op.Commit)
		}
		return nil
	case WriteStashApply, WriteStashPop, WriteStashDrop:
		return validateStashRef(op.Ref)
	case WriteCherryPick:
		return validateCommitHash(op.Commit)
	case WriteCherryPickAbort:
		return nil
	case WriteAddWorktree:
		if err := validateWriteBranch(op.Branch); err != nil {
			return err
		}
		if op.Worktree == "" || !filepath.IsAbs(op.Worktree) || strings.IndexByte(op.Worktree, 0) >= 0 {
			return invalid("worktree path %q is not absolute", op.Worktree)
		}
		return nil
	case WriteRemoveWorktree:
		if op.Worktree == "" || !filepath.IsAbs(op.Worktree) || strings.IndexByte(op.Worktree, 0) >= 0 {
			return invalid("worktree path %q is not absolute", op.Worktree)
		}
		return nil
	default:
		return invalid("unknown write kind %q", op.Kind)
	}
}

var (
	stashRefPattern   = regexp.MustCompile(`^stash@\{[0-9]+\}$`)
	commitHashPattern = regexp.MustCompile(`^[0-9a-fA-F]{4,64}$`)
)

// validateStashRef confines a stash operation to a stash entry name.
func validateStashRef(ref string) error {
	if !stashRefPattern.MatchString(ref) {
		return fmt.Errorf("%w: stash ref %q", ErrGitPathInvalid, ref)
	}
	return nil
}

// validateCommitHash confines a commit argument to a hexadecimal id, so it
// can never reach argv as an option.
func validateCommitHash(commit string) error {
	if !commitHashPattern.MatchString(commit) {
		return fmt.Errorf("%w: commit %q", ErrGitPathInvalid, commit)
	}
	return nil
}

// validateWriteBranch refuses a branch name git must not receive as an option
// or with bytes a command line cannot carry. git itself validates the ref
// format; this is the argv boundary.
func validateWriteBranch(name string) error {
	if name == "" || strings.TrimSpace(name) != name || strings.HasPrefix(name, "-") ||
		strings.IndexByte(name, 0) >= 0 {
		return fmt.Errorf("%w: %q is not a branch name", ErrGitPathInvalid, name)
	}
	return nil
}

// validateWorktreePath confines one new or removed worktree to the project
// root. The panel derives a worktree path beside its repository; a remote
// host accepts it only while the project contains it.
func validateWorktreePath(root, worktree string) error {
	root = filepath.Clean(root)
	worktree = filepath.Clean(worktree)
	if !filepath.IsAbs(worktree) || !pathWithin(root, worktree) {
		return fmt.Errorf("%w: worktree %q is outside project %q", ErrGitPathInvalid, worktree, root)
	}
	return nil
}

// Write runs one mutation on this machine or this host's machine.exec target.
// The repository is confined to the project exactly as a read is, and a
// worktree path must stay inside the project as well.
func (g localGit) Write(ctx context.Context, project ProjectRef, repo string, op WriteOp) (WriteResult, error) {
	if err := op.validate(); err != nil {
		return WriteResult{}, err
	}
	target, runner, err := g.host.repoCwd(ctx, project, repo)
	if err != nil {
		return WriteResult{}, err
	}
	if op.Kind == WriteAddWorktree || op.Kind == WriteRemoveWorktree {
		base, _, baseErr := g.host.target(ctx, project)
		if baseErr != nil {
			return WriteResult{}, baseErr
		}
		if err := validateWorktreePath(base.Cwd, op.Worktree); err != nil {
			return WriteResult{}, err
		}
	}
	working := git.New(runner, target.On, target.Cwd)
	var runErr error
	switch op.Kind {
	case WriteStage:
		runErr = working.Stage(ctx, op.Path)
	case WriteUnstage:
		runErr = working.Unstage(ctx, op.Path)
	case WriteStageAll:
		runErr = working.StageAll(ctx)
	case WriteUnstageAll:
		runErr = working.UnstageAll(ctx)
	case WriteCommit:
		runErr = working.Commit(ctx, op.Message)
	case WriteStash:
		runErr = working.Stash(ctx, op.Message)
	case WriteStashApply:
		runErr = working.StashApply(ctx, op.Ref)
	case WriteStashPop:
		runErr = working.StashPop(ctx, op.Ref)
	case WriteStashDrop:
		runErr = working.StashDrop(ctx, op.Ref)
	case WriteCherryPick:
		runErr = working.CherryPick(ctx, op.Commit)
	case WriteCherryPickAbort:
		runErr = working.CherryPickAbort(ctx)
	case WriteDiscard:
		runErr = working.Discard(ctx, op.Path)
	case WriteSwitchBranch:
		runErr = working.SwitchBranch(ctx, op.Name)
	case WriteCreateBranch:
		if op.Commit != "" {
			runErr = working.CreateBranchAt(ctx, op.Name, op.Commit)
		} else {
			runErr = working.CreateBranch(ctx, op.Name)
		}
	case WriteDeleteBranch:
		runErr = working.DeleteBranch(ctx, op.Name, op.Force)
	case WriteAddWorktree:
		runErr = working.AddWorktree(ctx, op.Worktree, op.Branch, op.Create)
	case WriteRemoveWorktree:
		runErr = working.RemoveWorktree(ctx, op.Worktree, op.Force)
	case WriteFetch:
		runErr = working.Fetch(ctx)
	case WritePull:
		runErr = working.Pull(ctx)
	case WritePush:
		runErr = working.Push(ctx)
	}
	if runErr != nil {
		// A command git refused still answered the request; the panel shows
		// its stderr exactly as it does for a local target.
		return WriteResult{Error: runErr.Error()}, nil
	}
	return WriteResult{}, nil
}
