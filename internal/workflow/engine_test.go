package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"jijm/internal/bot"
	"jijm/internal/hc"
)

// A terminal table outside the host's journal stands in for hc across the
// process boundary. Its write is the external effect the crashed host never
// got a chance to acknowledge.
type workerTable struct {
	dir             string
	killAfterLaunch bool
	offline         bool
}

func (w workerTable) ListByLabels(_ context.Context, labels map[string]string) (hc.ListResult, error) {
	if w.offline {
		return hc.ListResult{}, hc.ErrNotConnected
	}
	var t hc.Terminal
	err := readJSON(filepath.Join(w.dir, labels["jijm.attempt"]+".terminal"), &t)
	if errors.Is(err, os.ErrNotExist) {
		return hc.ListResult{}, nil
	}
	return hc.ListResult{Terminals: []hc.Terminal{t}}, err
}
func (w workerTable) Run(_ context.Context, spec hc.RunSpec) (hc.RunResult, error) {
	id := spec.Labels["jijm.attempt"]
	if id == "" || !spec.NoParent || id != spec.Name {
		return hc.RunResult{}, errors.New("unidentified worker")
	}
	f, err := os.OpenFile(filepath.Join(w.dir, "launches"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return hc.RunResult{}, err
	}
	_, err = fmt.Fprintln(f, id)
	if err == nil {
		err = f.Sync()
	}
	f.Close()
	if err != nil {
		return hc.RunResult{}, err
	}
	t := hc.Terminal{State: "live", Address: "terminal-" + id, Labels: spec.Labels, Cwd: spec.Cwd}
	if err = publish(filepath.Join(w.dir, id+".terminal"), t); err != nil {
		return hc.RunResult{}, err
	}
	if w.killAfterLaunch {
		syscall.Kill(os.Getpid(), syscall.SIGKILL)
	}
	return hc.RunResult{Terminal: t}, nil
}
func gitOK(t *testing.T, repo string, args ...string) string {
	t.Helper()
	out, err := git(t.Context(), repo, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
func repoFixture(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	gitOK(t, repo, "init", "-q")
	put(t, filepath.Join(repo, "seed"), "initial")
	gitOK(t, repo, "add", "seed")
	gitOK(t, repo, "commit", "-qm", "base")
	return repo
}
func current(t *testing.T, root, id string) State {
	t.Helper()
	_, st, err := Status(root, id)
	if err != nil {
		t.Fatal(err)
	}
	return st
}
func reconcile(t *testing.T, root, id string, w Workers) {
	t.Helper()
	if err := Reconcile(t.Context(), root, id, w); err != nil {
		t.Fatal(err)
	}
}
func submit(t *testing.T, root string, p Plan) Submission {
	t.Helper()
	s, err := Submit(t.Context(), root, p)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func fileText(t *testing.T, path string) string {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}

func replayEvent(t *testing.T, root string, crash bool) {
	t.Helper()
	runner := bot.RunnerFunc(func(ctx context.Context, r bot.RunRequest) (bot.RunResult, error) {
		var p Plan
		if err := json.Unmarshal(r.Events()[0].Payload, &p); err != nil {
			return bot.RunResult{}, err
		}
		if _, err := Submit(ctx, root, p); err != nil {
			return bot.RunResult{}, err
		}
		return bot.RunResult{}, Reconcile(ctx, root, p.ID, workerTable{dir: root, killAfterLaunch: crash})
	})
	eng, err := bot.Open(filepath.Join(root, "bot"), runner)
	if err != nil {
		t.Fatal(err)
	}
	got, err := eng.Tick(t.Context())
	if err != nil || !got.Ran {
		t.Fatalf("tick: %+v %v", got, err)
	}
}
func TestReplayAfterWorkerStartedBeforeAcknowledgement(t *testing.T) {
	if child := os.Getenv("JIJM_WORKFLOW_CRASH_CHILD"); child != "" {
		replayEvent(t, child, true)
		t.Fatal("fault did not fire")
	}
	root := t.TempDir()
	repo := repoFixture(t)
	p := Plan{ID: "event-1", Repo: repo, Steps: []Step{{ID: "work", Worker: []string{"example-worker"}, Check: []string{"test", "-f", "result"}}}}
	b, _ := json.Marshal(p)
	eng, err := bot.Open(filepath.Join(root, "bot"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.Enqueue(bot.Event{ID: "source-1", Type: "dispatch", Payload: b}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestReplayAfterWorkerStartedBeforeAcknowledgement$")
	cmd.Env = append(os.Environ(), "JIJM_WORKFLOW_CRASH_CHILD="+root)
	out, err := cmd.CombinedOutput()
	if err == nil || cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("child not killed: %s %v", out, err)
	}
	a := current(t, root, p.ID).Steps["work"]
	if !a.Dispatched || a.Terminal != "" {
		t.Fatalf("fault missed the launch/ack gap: %+v", a)
	}
	replayEvent(t, root, false)
	w := workerTable{dir: root}
	a = current(t, root, p.ID).Steps["work"]
	if a.State != "running" || a.Terminal != "terminal-"+a.ID {
		t.Fatalf("did not adopt: %+v", a)
	}
	// Loss of visibility, then an authoritative empty list, neither authorizes
	// a second launch for an attempt that may have already run.
	w.offline = true
	reconcile(t, root, p.ID, w)
	if current(t, root, p.ID).Steps["work"].State != "pending_review" {
		t.Fatal("expected pending_review")
	}
	w.offline = false
	if err = os.Remove(filepath.Join(root, a.ID+".terminal")); err != nil {
		t.Fatal(err)
	}
	reconcile(t, root, p.ID, w)
	if current(t, root, p.ID).Steps["work"].State != "pending_review" {
		t.Fatal("missing terminal was treated as safe to retry")
	}
	dir := filepath.Join(root, "work", a.ID)
	put(t, filepath.Join(dir, "result"), "candidate")
	gitOK(t, dir, "add", "result")
	gitOK(t, dir, "commit", "-qm", "final")
	sha := gitOK(t, dir, "rev-parse", "HEAD")
	gitOK(t, dir, "update-ref", "refs/jijm/offers/"+a.ID, sha)
	// A missing completion notification and no connection to hc: Git alone
	// provides an immutable candidate to check and deliver.
	w.offline = true
	reconcile(t, root, p.ID, w)
	if current(t, root, p.ID).Delivered != sha || fileText(t, filepath.Join(root, "launches")) != a.ID+"\n" {
		t.Fatal("duplicate launch or missing delivery")
	}
}

func TestDependenciesChecksAndDeliveryRecovery(t *testing.T) {
	repo := repoFixture(t)
	root := t.TempDir()
	w := workerTable{dir: root}
	counts := filepath.Join(root, "checks")
	verify := func(files string) []string {
		return []string{"sh", "-ec", "for f in " + files + "; do test -f \"$f\"; done; echo ok >> \"$1\"", "check", counts}
	}
	p := Plan{ID: "join", Repo: repo, Steps: []Step{
		{ID: "final", Needs: []string{"a", "b"}, Check: verify("a b")},
		{ID: "a", Worker: []string{"worker"}, Check: verify("a")},
		{ID: "b", Worker: []string{"worker"}, Check: verify("b")},
	}}
	s := submit(t, root, p)
	reconcile(t, root, p.ID, w)
	st := current(t, root, p.ID)
	for _, id := range []string{"a", "b"} {
		dir := filepath.Join(root, "work", st.Steps[id].ID)
		put(t, filepath.Join(dir, id), "ok")
		gitOK(t, dir, "add", id)
		gitOK(t, dir, "commit", "-qm", id)
		reconcile(t, root, p.ID, w)
		if current(t, root, p.ID).Steps[id].Candidate != "" {
			t.Fatal("accepted an intermediate commit from a live worker")
		}
		gitOK(t, dir, "update-ref", "refs/jijm/offers/"+st.Steps[id].ID, "HEAD")
		// The check must ignore dirt left in the original worker checkout.
		if err := os.Remove(filepath.Join(dir, id)); err != nil {
			t.Fatal(err)
		}
	}
	reconcile(t, root, p.ID, w)
	st = current(t, root, p.ID)
	if st.Delivered != "" || st.Steps["final"].State != "queued" || !st.Steps["a"].Check.Passed || !st.Steps["b"].Check.Passed {
		t.Fatalf("bad checkpoint: %+v", st)
	}
	// Every pass reloads from disk; dependencies passed before this restart.
	reconcile(t, root, p.ID, w)
	st = current(t, root, p.ID)
	sha := st.Delivered
	if sha == "" || sha != st.Steps["final"].Check.Commit {
		t.Fatal("join did not deliver checked version")
	}
	for _, id := range []string{"a", "b"} {
		gitOK(t, repo, "merge-base", "--is-ancestor", st.Steps[id].Candidate, sha)
	}
	if gitOK(t, repo, "rev-parse", "HEAD") != s.Commit {
		t.Fatal("changed user's checkout")
	}
	// Emulate death after receipt publication, before updating local status.
	st.Delivered = ""
	if err := save(root, p.ID, st); err != nil {
		t.Fatal(err)
	}
	reconcile(t, root, p.ID, w)
	if current(t, root, p.ID).Delivered != sha || strings.Count(fileText(t, counts), "ok") != 3 {
		t.Fatal("recovery repeated a check or lost the delivery")
	}
	other := Plan{ID: "same-version", Repo: repo, Base: sha, Steps: []Step{{ID: "final", Check: verify("a b")}}}
	submit(t, root, other)
	reconcile(t, root, other.ID, w)
	receipts, _ := filepath.Glob(filepath.Join(root, "*.delivery"))
	if len(receipts) != 1 || current(t, root, other.ID).Delivered != sha {
		t.Fatalf("same version: %v", receipts)
	}
}
func TestFailedAcceptanceStopsDependents(t *testing.T) {
	root := t.TempDir()
	repo := repoFixture(t)
	w := workerTable{dir: root}
	p := Plan{ID: "bad", Repo: repo, Steps: []Step{
		{ID: "test", Check: []string{"sh", "-c", "echo bad; exit 1"}},
		{ID: "next", Needs: []string{"test"}, Worker: []string{"unused"}, Check: []string{"true"}},
	}}
	submit(t, root, p)
	reconcile(t, root, p.ID, w)
	st := current(t, root, p.ID)
	if st.Delivered != "" || st.Steps["next"].Dispatched || st.Steps["test"].Check.Passed || !strings.Contains(st.Steps["test"].Detail, "bad") {
		t.Fatalf("bad failure handling: %+v", st)
	}
}
func TestConcurrentSubmitAndReconcile(t *testing.T) {
	root := t.TempDir()
	repo := repoFixture(t)
	p := Plan{ID: "concurrent", Repo: repo, Steps: []Step{{ID: "work", Worker: []string{"worker"}, Check: []string{"true"}}}}
	var wg sync.WaitGroup
	ctx := t.Context()
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := Submit(ctx, root, p); err != nil {
				t.Error(err)
				return
			}
			if err := Reconcile(ctx, root, p.ID, workerTable{dir: root}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	st := current(t, root, p.ID)
	if fileText(t, filepath.Join(root, "launches")) != st.Steps["work"].ID+"\n" {
		t.Fatal("more than one external launch")
	}
	gitOK(t, repo, "commit", "--allow-empty", "-qm", "new HEAD")
	if submit(t, root, p).Commit == gitOK(t, repo, "rev-parse", "HEAD") {
		t.Fatal("replayed plan changed base")
	}
	p.Steps[0].Worker = []string{"different"}
	if _, err := Submit(ctx, root, p); err == nil {
		t.Fatal("conflicting replay accepted")
	}
}

// Kill the owner while its verifier is still using the checkout. Recovery
// must preserve the pinned SHA across a later offer and avoid two validators
// fighting over that checkout.
func TestCrashDuringVerification(t *testing.T) {
	const id = "check-crash"
	if root := os.Getenv("JIJM_TEST_CHECK_CHILD"); root != "" {
		reconcile(t, root, id, nil)
		return
	}
	repo := repoFixture(t)
	root := t.TempDir()
	marker := filepath.Join(root, "checks-started")
	release := filepath.Join(root, "release-check")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0600) })
	p := Plan{ID: id, Repo: repo, Steps: []Step{{ID: "task", Worker: []string{"worker"}, Check: []string{"sh", "-ec", `git rev-parse HEAD >> "$1"
while [ ! -f "$2" ]; do sleep 0.05; done
test "$(cat seed)" = candidate`, "check", marker, release}}}}
	submit(t, root, p)
	reconcile(t, root, id, workerTable{dir: root})
	a := current(t, root, id).Steps["task"]
	dir := filepath.Join(root, "work", a.ID)
	offer := func(content string) string {
		put(t, filepath.Join(dir, "seed"), content)
		gitOK(t, dir, "commit", "-qam", content)
		gitOK(t, dir, "update-ref", "refs/jijm/offers/"+a.ID, "HEAD")
		return gitOK(t, dir, "rev-parse", "HEAD")
	}
	sha := offer("candidate")
	child := exec.Command(os.Args[0], "-test.run=^TestCrashDuringVerification$")
	child.Env = append(os.Environ(), "JIJM_TEST_CHECK_CHILD="+root)
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if child.ProcessState == nil {
			_ = child.Process.Kill()
			_ = child.Wait()
		}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		b, _ := os.ReadFile(marker)
		if strings.TrimSpace(string(b)) == sha {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("verifier did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = child.Wait()
	if st := current(t, root, id); st.Steps["task"].Candidate != sha || st.Steps["task"].Check != nil {
		t.Fatal("candidate was not checkpointed before verification")
	}
	offer("later")
	bounded, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := Reconcile(bounded, root, id, nil); err != nil {
		t.Fatal(err)
	}
	if st := current(t, root, id); st.Steps["task"].State != "pending_review" || st.Delivered != "" {
		t.Fatal("validation lease ignored")
	}
	put(t, release, "ok")
	deadline = time.Now().Add(10 * time.Second)
	for current(t, root, id).Delivered == "" {
		if time.Now().After(deadline) {
			t.Fatal("did not recover verification")
		}
		reconcile(t, root, id, nil)
		time.Sleep(20 * time.Millisecond)
	}
	if current(t, root, id).Delivered != sha || fileText(t, marker) != sha+"\n"+sha+"\n" {
		t.Fatal("did not recheck the exact candidate")
	}
}

func TestSubmitEmptyOptionalListsAndInvalidGraph(t *testing.T) {
	root, repo := t.TempDir(), repoFixture(t)
	s := Step{ID: "only", Needs: []string{}, Worker: []string{}, Check: []string{"true"}}
	p := Plan{ID: "valid", Repo: repo, Steps: []Step{s}}
	submit(t, root, p)
	p.Steps[0].Needs = nil
	submit(t, root, p)
	for name, steps := range map[string][]Step{
		"cycle":            {{ID: "a", Needs: []string{"b"}, Check: s.Check}, {ID: "b", Needs: []string{"a"}, Check: s.Check}},
		"dangling":         {{ID: "a", Needs: []string{"missing"}, Check: s.Check}},
		"multiple-outputs": {s, {ID: "other", Check: s.Check}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Submit(t.Context(), root, Plan{ID: name, Repo: repo, Steps: steps}); err == nil {
				t.Fatal("accepted invalid plan")
			}
		})
	}
}
