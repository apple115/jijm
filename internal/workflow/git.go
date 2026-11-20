package workflow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// A host started from a Git command may inherit the caller's index and
// repository. All host Git operations and acceptance commands must instead
// observe their assigned repository and checkout.
func checkoutEnv() []string {
	env := os.Environ()
	keep := env[:0]
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE":
		default:
			keep = append(keep, entry)
		}
	}
	return keep
}

func git(ctx context.Context, repo string, args ...string) (string, error) {
	argv := append([]string{"-C", repo, "-c", "core.hooksPath=" + os.DevNull, "-c", "user.name=jijm", "-c", "user.email=jijm@localhost"}, args...)
	cmd := exec.CommandContext(ctx, "git", argv...)
	cmd.Env = checkoutEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(b)), nil
}

func ancestor(ctx context.Context, repo, first, second string) (bool, error) {
	_, err := git(ctx, repo, "merge-base", "--is-ancestor", first, second)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

// A dependent worker starts with the exact accepted inputs, including both
// parents of a fork. No checkout, index or ref in the user's working tree is
// used for the merge.
func stepInput(ctx context.Context, s Submission, step Step, st State) (string, error) {
	input := s.Commit
	for _, dep := range step.Needs {
		next := st.Steps[dep].Candidate
		ff, err := ancestor(ctx, s.Repository, input, next)
		if err != nil {
			return "", err
		}
		if ff {
			input = next
			continue
		}
		already, err := ancestor(ctx, s.Repository, next, input)
		if err != nil {
			return "", err
		}
		if already {
			continue
		}
		tree, err := git(ctx, s.Repository, "merge-tree", "--write-tree", input, next)
		if err != nil {
			return "", fmt.Errorf("merge inputs for %s: %w", dep, err)
		}
		input, err = git(ctx, s.Repository, "commit-tree", tree, "-p", input, "-p", next, "-m", "Integrate inputs for "+s.ID+"/"+step.ID)
		if err != nil {
			return "", err
		}
	}
	return input, nil
}

func branch(a *Attempt) string { return "jijm/" + a.ID }

// ensureWorkerTree only prepares an attempt before its dispatch intent. A
// partial worktree creation is never repaired by resetting an existing tree.
func ensureWorkerTree(ctx context.Context, repo, dir string, a *Attempt) error {
	ref := "refs/heads/" + branch(a)
	if _, err := os.Stat(dir); err == nil {
		top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
		if err != nil {
			return err
		}
		top, err = filepath.EvalSymlinks(top)
		if err != nil {
			return err
		}
		want, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return err
		}
		current, err := git(ctx, dir, "symbolic-ref", "HEAD")
		if err != nil {
			return err
		}
		if top != want || current != ref {
			return fmt.Errorf("unexpected worktree at %s", dir)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	// update-ref with a null old value is creation-only.
	_, err := git(ctx, repo, "show-ref", "--verify", "--quiet", ref)
	if err != nil {
		if _, err = git(ctx, repo, "update-ref", ref, a.Input, strings.Repeat("0", len(a.Input))); err != nil {
			return err
		}
	}
	_, err = git(ctx, repo, "worktree", "add", "--", dir, branch(a))
	return err
}

// Checks operate on a fresh detached checkout. A crashed check can be run
// again against the same immutable commit without inheriting dirty files.
func check(ctx context.Context, repo, root, attempt, sha string, argv []string) (*Result, error) {
	// This lock also travels as an inherited fd to the check. If the host
	// dies, an outstanding verifier can finish in its original checkout
	// before a new host reuses or removes that checkout.
	lease, err := os.OpenFile(filepath.Join(root, attempt+".check-lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	defer lease.Close()
	if err = syscall.Flock(int(lease.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, fmt.Errorf("cannot acquire validation checkout: %w", err)
	}
	dir := filepath.Join(root, "verify-"+attempt)
	if _, err = os.Lstat(dir); err == nil {
		if _, err = git(ctx, repo, "worktree", "remove", "--force", "--", dir); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if _, err = git(ctx, repo, "worktree", "add", "--force", "--detach", "--", dir, sha); err != nil {
		return nil, err
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _ = git(clean, repo, "worktree", "remove", "--force", "--", dir)
	}()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = checkoutEnv()
	cmd.ExtraFiles = []*os.File{lease}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	var log tail
	cmd.Stdout = &log
	cmd.Stderr = &log
	err = cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil {
		return &Result{Commit: sha, Passed: true}, nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return nil, err
	}
	return &Result{Commit: sha, Detail: fmt.Sprintf("%v: %s", err, strings.TrimSpace(string(log)))}, nil
}

type tail []byte

func (t *tail) Write(p []byte) (int, error) {
	const limit = 2048
	n := len(p)
	if n >= limit {
		*t = append((*t)[:0], p[n-limit:]...)
	} else {
		*t = append(*t, p...)
		if len(*t) > limit {
			*t = (*t)[len(*t)-limit:]
		}
	}
	return n, nil
}
