package host

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/hc"
)

type queuedSubmit struct {
	mu    sync.Mutex
	fns   []func()
	ready chan struct{}
}

func newQueuedSubmit() *queuedSubmit {
	return &queuedSubmit{ready: make(chan struct{}, 1)}
}

func (q *queuedSubmit) post(fn func()) {
	q.mu.Lock()
	q.fns = append(q.fns, fn)
	q.mu.Unlock()
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

func (q *queuedSubmit) drain() int {
	q.mu.Lock()
	fns := q.fns
	q.fns = nil
	q.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
	return len(fns)
}

func (q *queuedSubmit) pending() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.fns)
}

type countingLookup struct {
	mu      sync.Mutex
	calls   int
	project ProjectTarget
	ok      bool
}

func (l *countingLookup) lookup(string) (ProjectTarget, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	return l.project, l.ok
}

func (l *countingLookup) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls
}

type fakeExecCaller struct {
	specs []hc.ExecSpec
	fn    func(hc.ExecSpec) hc.ExecResult
	err   error
}

func (f *fakeExecCaller) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	f.specs = append(f.specs, spec)
	if f.err != nil {
		return hc.ExecResult{}, f.err
	}
	if f.fn == nil {
		return hc.ExecResult{}, nil
	}
	return f.fn(spec), nil
}

func int32Ptr(v int32) *int32 { return &v }

func TestServerHostCanceledLookupReturnsPromptlyWithoutLookup(t *testing.T) {
	submit := newQueuedSubmit()
	lookup := &countingLookup{project: ProjectTarget{Cwd: "/work"}, ok: true}
	h := NewServerHost(ServerConfig{
		ID:     "local",
		Lookup: lookup.lookup,
		Submit: submit.post,
		Exec:   func() ExecCaller { return &fakeExecCaller{} },
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	_, err := h.ResolveTarget(ctx, ProjectRef{ProjectID: "proj-1"})
	elapsed := time.Since(start)
	if elapsed > time.Second {
		t.Fatalf("canceled lookup waited %v", elapsed)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if submit.pending() != 0 {
		t.Fatalf("queued %d owner callbacks after cancellation", submit.pending())
	}
	if got := lookup.count(); got != 0 {
		t.Fatalf("lookup ran %d times after cancellation", got)
	}
}

func TestServerHostCanceledWhileLookupQueuedSkipsLookup(t *testing.T) {
	submit := newQueuedSubmit()
	lookup := &countingLookup{project: ProjectTarget{Cwd: "/work"}, ok: true}
	h := NewServerHost(ServerConfig{
		ID:     "local",
		Lookup: lookup.lookup,
		Submit: submit.post,
		Exec:   func() ExecCaller { return &fakeExecCaller{} },
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type answer struct {
		target Target
		err    error
	}
	done := make(chan answer, 1)
	go func() {
		target, err := h.ResolveTarget(ctx, ProjectRef{ProjectID: "proj-1"})
		done <- answer{target: target, err: err}
	}()
	<-submit.ready
	cancel()

	select {
	case got := <-done:
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", got.err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled lookup did not return promptly")
	}
	if drained := submit.drain(); drained != 1 {
		t.Fatalf("drained %d owner callbacks, want 1", drained)
	}
	if got := lookup.count(); got != 0 {
		t.Fatalf("lookup ran %d times after cancellation", got)
	}
}

func TestServerHostLookupTimeoutNeverRunsLookup(t *testing.T) {
	submit := newQueuedSubmit()
	lookup := &countingLookup{project: ProjectTarget{Cwd: "/work"}, ok: true}
	h := NewServerHost(ServerConfig{
		ID:      "local",
		Lookup:  lookup.lookup,
		Submit:  submit.post,
		Exec:    func() ExecCaller { return &fakeExecCaller{} },
		Timeout: 20 * time.Millisecond,
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	start := time.Now()
	_, err := h.ResolveTarget(ctx, ProjectRef{ProjectID: "proj-1"})
	if !errors.Is(err, ErrNotReady) {
		t.Fatalf("err = %v, want ErrNotReady", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("lookup timeout took %v", elapsed)
	}
	if drained := submit.drain(); drained != 1 {
		t.Fatalf("drained %d owner callbacks, want 1", drained)
	}
	if got := lookup.count(); got != 0 {
		t.Fatalf("lookup ran %d times after a timeout", got)
	}
}

func TestServerHostPathTargetSkipsLookup(t *testing.T) {
	submit := newQueuedSubmit()
	lookup := &countingLookup{project: ProjectTarget{Cwd: "/wrong"}, ok: true}
	exec := &fakeExecCaller{}
	h := NewServerHost(ServerConfig{
		ID:     "local",
		Lookup: lookup.lookup,
		Submit: submit.post,
		Exec:   func() ExecCaller { return exec },
	})

	target, err := h.ResolveTarget(context.Background(), ProjectRef{
		ProjectID: "proj-1",
		Machine:   "vps",
		Cwd:       "/srv/work",
	})
	if err != nil {
		t.Fatal(err)
	}
	if target.On != "vps" || target.Cwd != "/srv/work" {
		t.Fatalf("target = %+v, want the requested path", target)
	}
	if submit.pending() != 0 || lookup.count() != 0 {
		t.Fatalf("path target touched the project list: queued %d lookups %d", submit.pending(), lookup.count())
	}
	runner, ok := target.Runner.(HCGitRunner)
	if !ok || runner.ExecCaller != exec {
		t.Fatalf("runner = %#v, want the host's machine.exec caller", target.Runner)
	}
}

func TestServerHostResolvesProjectThroughCounterpart(t *testing.T) {
	submitted := make(chan func(), 1)
	lookup := &countingLookup{project: ProjectTarget{Cwd: "/work/proj"}, ok: true}
	exec := &fakeExecCaller{}
	h := NewServerHost(ServerConfig{
		ID:     "local",
		Lookup: lookup.lookup,
		Submit: func(fn func()) { submitted <- fn },
		Exec:   func() ExecCaller { return exec },
	})
	type answer struct {
		target Target
		err    error
	}
	done := make(chan answer, 1)
	go func() {
		target, err := h.ResolveTarget(context.Background(), ProjectRef{ProjectID: "proj-1"})
		done <- answer{target: target, err: err}
	}()
	(<-submitted)()
	got := <-done
	if got.err != nil {
		t.Fatal(got.err)
	}
	if got.target.Cwd != "/work/proj" || got.target.On != "" {
		t.Fatalf("target = %+v", got.target)
	}
	runner, ok := got.target.Runner.(HCGitRunner)
	if !ok || runner.ExecCaller != exec {
		t.Fatalf("runner = %#v, want the host's machine.exec caller", got.target.Runner)
	}
}

func TestServerHostUnknownProject(t *testing.T) {
	h := NewServerHost(ServerConfig{
		ID:     "local",
		Lookup: (&countingLookup{}).lookup,
		Exec:   func() ExecCaller { return &fakeExecCaller{} },
	})
	if _, err := h.ResolveTarget(context.Background(), ProjectRef{ProjectID: "missing"}); !errors.Is(err, ErrUnknownProject) {
		t.Fatalf("err = %v, want ErrUnknownProject", err)
	}
}

func TestServerHostWithoutExecLeavesRunnerNil(t *testing.T) {
	h := NewServerHost(ServerConfig{ID: "local"})
	target, err := h.ResolveTarget(context.Background(), ProjectRef{Cwd: "/work"})
	if err != nil {
		t.Fatal(err)
	}
	if target.Runner != nil {
		t.Fatalf("runner = %#v, want nil without a machine.exec caller", target.Runner)
	}
}

func TestHCGitRunnerMapsMachineExec(t *testing.T) {
	exec := &fakeExecCaller{fn: func(hc.ExecSpec) hc.ExecResult {
		return hc.ExecResult{
			Stdout: "out", Stderr: "err", Code: int32Ptr(3), TimedOut: true, Truncated: true,
		}
	}}
	runner := HCGitRunnerFor(exec, 7*time.Second)
	res, err := runner.Exec(context.Background(), "vps", "/work", []string{"git", "status"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stdout != "out" || res.Stderr != "err" || res.Code != 3 || !res.TimedOut || !res.Truncated {
		t.Fatalf("result = %+v", res)
	}
	spec := exec.specs[0]
	if spec.On != "vps" || spec.Cwd != "/work" || strings.Join(spec.Argv, " ") != "git status" || spec.Timeout != 7*time.Second {
		t.Fatalf("spec = %+v", spec)
	}
	if HCGitRunnerFor(nil, 0) != nil {
		t.Fatal("HCGitRunnerFor(nil) is not nil")
	}
}

func TestHCGitRunnerKeepsTheFailedSpawn(t *testing.T) {
	boom := errors.New("spawn failed")
	runner := HCGitRunnerFor(&fakeExecCaller{err: boom}, 0)
	if _, err := runner.Exec(context.Background(), "", "/work", []string{"git"}); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the spawn failure", err)
	}
}

func TestHCGitHubDepsRunsOnTheProjectMachine(t *testing.T) {
	exec := &fakeExecCaller{fn: func(hc.ExecSpec) hc.ExecResult {
		return hc.ExecResult{Stdout: "gh out", Stderr: "gh err"}
	}}
	deps := HCGitHubDeps(func() ExecCaller { return exec }, nil, nil, 9*time.Second)
	if deps.FindGH != nil || deps.FindGit != nil || deps.Timeout != 9*time.Second {
		t.Fatalf("deps = %+v", deps)
	}
	runner := deps.Runner("vps")
	if runner == nil {
		t.Fatal("runner is nil")
	}
	res, err := runner.Run(context.Background(), "/work/repo", []string{"gh", "pr", "view"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stdout != "gh out" || res.Stderr != "gh err" || res.Code != -1 {
		t.Fatalf("result = %+v", res)
	}
	spec := exec.specs[0]
	if spec.On != "vps" || spec.Cwd != "/work/repo" || spec.Timeout != 9*time.Second {
		t.Fatalf("spec = %+v", spec)
	}
	if HCGitHubDeps(nil, nil, nil, 0).Runner("") != nil {
		t.Fatal("deps without a caller built a runner")
	}
}
