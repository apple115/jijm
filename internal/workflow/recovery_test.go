package workflow

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Exercise the boundary after the real verifier exits zero and its checkout
// is cleaned up, but before its result reaches the durable workflow state.
func TestColdStartAfterSuccessfulUnrecordedCheck(t *testing.T) {
	const id = "cold-start"
	if root := os.Getenv("JIJM_UNRECORDED_CHECK_CHILD"); root != "" {
		crash := func(ctx context.Context, repo, dir, attempt, sha string, argv []string) (*Result, error) {
			result, err := check(ctx, repo, dir, attempt, sha, argv)
			if err == nil && result.Passed && argv[len(argv)-1] == "second" {
				if err := syscall.Kill(os.Getpid(), syscall.SIGKILL); err != nil {
					t.Fatal(err)
				}
			}
			return result, err
		}
		if err := reconcileWithCheck(t.Context(), root, id, nil, crash); err != nil {
			t.Fatal(err)
		}
		t.Fatal("missed post-verification fault")
	}
	repo, root := repoFixture(t), t.TempDir()
	trace := filepath.Join(root, "checks")
	verify := func(name string) []string {
		return []string{"sh", "-ec", `printf '%s %s\n' "$2" "$(git rev-parse HEAD)" >> "$1"`, "check", trace, name}
	}
	p := Plan{ID: id, Repo: repo, Steps: []Step{
		{ID: "first", Worker: []string{"worker"}, Check: verify("first")},
		{ID: "second", Needs: []string{"first"}, Check: verify("second")},
		{ID: "last", Needs: []string{"second"}, Check: verify("last")},
	}}
	submit(t, root, p)
	reconcile(t, root, id, workerTable{dir: root})
	a := current(t, root, id).Steps["first"]
	dir := filepath.Join(root, "work", a.ID)
	gitOK(t, dir, "commit", "--allow-empty", "-qm", "candidate")
	sha := gitOK(t, dir, "rev-parse", "HEAD")
	gitOK(t, dir, "update-ref", "refs/jijm/offers/"+a.ID, sha)
	child := exec.Command(os.Args[0], "-test.run=^TestColdStartAfterSuccessfulUnrecordedCheck$")
	child.Env = append(os.Environ(), "JIJM_UNRECORDED_CHECK_CHILD="+root)
	out, err := child.CombinedOutput()
	if err == nil || child.ProcessState == nil || child.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("unexpected verifier exit: %v %s", err, out)
	}
	before := current(t, root, id)
	if before.Steps["first"].Check == nil || !before.Steps["first"].Check.Passed || before.Steps["second"].Candidate != sha || before.Steps["second"].Check != nil || before.Delivered != "" {
		t.Fatalf("wrong crash checkpoint: %+v", before)
	}
	first, second, last := "first "+sha+"\n", "second "+sha+"\n", "last "+sha+"\n"
	if got := fileText(t, trace); got != first+second {
		t.Fatalf("before reboot: %q", got)
	}
	// Simulate losing all hc process state. A fresh host service must discover
	// work from its journal on startup alone, without a completion event.
	if err := os.Remove(filepath.Join(root, a.ID+".terminal")); err != nil {
		t.Fatal(err)
	}
	gitOK(t, dir, "commit", "--allow-empty", "-qm", "later")
	gitOK(t, dir, "update-ref", "refs/jijm/offers/"+a.ID, "HEAD")
	svc := Start(t.Context(), root, workerTable{dir: root, offline: true})
	defer svc.Close()
	deadline := time.Now().Add(10 * time.Second)
	for current(t, root, id).Delivered != sha {
		if time.Now().After(deadline) {
			t.Fatal("cold start did not deliver pinned commit")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := fileText(t, trace); got != first+second+second+last {
		t.Fatalf("replayed checks: %q", got)
	}
	receipts, err := filepath.Glob(filepath.Join(root, "*.delivery"))
	if err != nil || len(receipts) != 1 || fileText(t, filepath.Join(root, "launches")) != a.ID+"\n" {
		t.Fatal("duplicate dispatch or delivery", receipts, err)
	}
}
