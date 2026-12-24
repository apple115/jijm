package host

import (
	"context"
	"fmt"
	"jijm/internal/model"
	"path/filepath"
	"regexp"
	"strings"
)

// The Git domain's one mutation entry point. Every write the panel offers is
// one WriteOp, so the local host, the wire and a host-side implementation all
// answer the same question, and the server validates paths in one place,
// exactly as the read methods do.

// Write kinds are defined in internal/model; aliased here.
const (
	WriteStage           = model.WriteStage
	WriteUnstage         = model.WriteUnstage
	WriteStageAll        = model.WriteStageAll
	WriteUnstageAll      = model.WriteUnstageAll
	WriteCommit          = model.WriteCommit
	WriteStash           = model.WriteStash
	WriteDiscard         = model.WriteDiscard
	WriteSwitchBranch    = model.WriteSwitchBranch
	WriteCreateBranch    = model.WriteCreateBranch
	WriteDeleteBranch    = model.WriteDeleteBranch
	WriteAddWorktree     = model.WriteAddWorktree
	WriteRemoveWorktree  = model.WriteRemoveWorktree
	WriteFetch           = model.WriteFetch
	WritePull            = model.WritePull
	WritePush            = model.WritePush
	WriteStashApply      = model.WriteStashApply
	WriteStashPop        = model.WriteStashPop
	WriteStashDrop       = model.WriteStashDrop
	WriteCherryPick      = model.WriteCherryPick
	WriteCherryPickAbort = model.WriteCherryPickAbort
)

type WriteOp = model.WriteOp

type WriteResult = model.WriteResult

// validate checks the fields one kind uses before any command runs, so an
// invalid request cannot reach git and a refused path cannot reach the disk.
func validateWriteOp(op WriteOp) error {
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
	if err := validateWriteOp(op); err != nil {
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
	working := g.host.gitRepo(runner, target.On, target.Cwd, 0)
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
