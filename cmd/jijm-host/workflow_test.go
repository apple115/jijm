package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"jijm/internal/hc"
	"jijm/internal/workflow"
)

func proxyHC() int {
	cut := os.Getenv("JIJM_TEST_DISCONNECT")
	if _, err := os.Stat(cut); err == nil {
		return 1
	}
	backend := exec.Command(os.Getenv("JIJM_TEST_HC_BIN"), "connect")
	in, err := backend.StdinPipe()
	if err != nil {
		return 1
	}
	out, err := backend.StdoutPipe()
	if err != nil {
		return 1
	}
	if err = backend.Start(); err != nil {
		return 1
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		tick := time.NewTicker(25 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if _, err := os.Stat(cut); err == nil {
					_ = backend.Process.Kill()
					return
				}
			}
		}
	}()
	var runID atomic.Int64
	go func() {
		defer in.Close()
		scan := bufio.NewScanner(os.Stdin)
		scan.Buffer(make([]byte, 4096), 16<<20)
		for scan.Scan() {
			var req struct {
				ID     int64
				Method string
				Params struct{ Labels map[string]string }
			}
			if json.Unmarshal(scan.Bytes(), &req) == nil {
				if req.Method == "terminal.run" {
					runID.Store(req.ID)
				}
				if req.Method == "terminal.list" && req.Params.Labels["jijm.attempt"] != "" {
					gate := cut + ".lookup"
					for {
						if _, err := os.Stat(gate); err != nil {
							break
						}
						select {
						case <-done:
							return
						case <-time.After(20 * time.Millisecond):
						}
					}
				}
			}
			if _, err := fmt.Fprintln(in, scan.Text()); err != nil {
				return
			}
		}
	}()
	scan := bufio.NewScanner(out)
	scan.Buffer(make([]byte, 4096), 16<<20)
	for scan.Scan() {
		var resp struct {
			ID     int64
			Result hc.RunResult
		}
		if json.Unmarshal(scan.Bytes(), &resp) == nil && resp.ID != 0 && resp.ID == runID.Load() && resp.Result.Address != "" {
			f, err := os.OpenFile(os.Getenv("JIJM_TEST_RECEIPT"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err == nil {
				fmt.Fprint(f, resp.Result.Address)
				f.Close()
				continue
			}
		}
		if _, err := fmt.Fprintln(os.Stdout, scan.Text()); err != nil {
			break
		}
	}
	in.Close()
	backend.Wait()
	return 0
}

type reportedWorkflow struct {
	ID                   string              `json:"id"`
	Output               string              `json:"output"`
	Dependencies         map[string][]string `json:"dependencies"`
	Delivered            string              `json:"delivered"`
	DeliveryRecordedAtMS int64               `json:"delivery_recorded_at_ms"`
	Steps                map[string]struct {
		ID              string `json:"attempt"`
		State           string `json:"state"`
		Terminal        string `json:"terminal"`
		Dispatched      bool   `json:"dispatch_intent"`
		Candidate       string `json:"candidate"`
		CandidateSource string `json:"candidate_source"`
		ReceivedAtMS    int64  `json:"candidate_received_at_ms"`
		Worker          struct {
			Freshness    string `json:"freshness"`
			State        string `json:"state"`
			Source       string `json:"source"`
			ObservedAtMS int64  `json:"last_observed_at_ms"`
			ProbeAtMS    int64  `json:"probe_started_at_ms"`
			FinishedAtMS int64  `json:"finished_at_ms"`
		} `json:"worker_observation"`
		Check *struct {
			Commit       string `json:"commit"`
			Passed       bool   `json:"passed"`
			RecordedAtMS int64  `json:"recorded_at_ms"`
		} `json:"check"`
	} `json:"steps"`
}

func TestHostWorkflowRecoversUnacknowledgedHCLaunch(t *testing.T) {
	switch os.Getenv("JIJM_TEST_WORKFLOW_ROLE") {
	case "proxy":
		os.Exit(proxyHC())
	case "host":
		os.Exit(run(context.Background(), []string{"run"}, io.Discard, os.Stderr))
	}
	if os.Getenv("JIJM_TEST_REAL_HC") != "1" {
		t.Skip("set JIJM_TEST_REAL_HC=1 to exercise an installed hc")
	}
	realHC, err := exec.LookPath("hc")
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	docs := filepath.Join(dir, "docs")
	if err = os.MkdirAll(docs, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path, text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(docs, "migration.done"), "{}", 0600)
	repo := filepath.Join(dir, "repo")
	if err = os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		prefix := []string{"-C", repo, "-c", "core.hooksPath=" + os.DevNull, "-c", "user.email=test@localhost", "-c", "user.name=test"}
		if out, err := exec.Command("git", append(prefix, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s: %v", args, out, err)
		}
	}
	git("init", "-q")
	git("commit", "-qm", "base", "--allow-empty")
	gate := filepath.Join(dir, "hc")
	received := filepath.Join(dir, "received")
	write(gate, `#!/bin/sh
if [ "$1" = connect ]; then
 export JIJM_TEST_WORKFLOW_ROLE=proxy
 exec "$JIJM_TEST_BIN" -test.run=^TestHostWorkflowRecoversUnacknowledgedHCLaunch$
fi
exec "$JIJM_TEST_HC_BIN" "$@"
`, 0700)
	fakeClaude := filepath.Join(dir, "idle-claude.sh")
	write(fakeClaude, "#!/bin/sh\nwhile IFS= read -r line; do :; done\n", 0700)
	env := map[string]string{
		"JIJM_CLAUDE":          fakeClaude,
		"JIJM_TEST_BIN":        binary,
		"JIJM_TEST_HC_BIN":     realHC,
		"JIJM_TEST_RECEIPT":    received,
		"JIJM_TEST_DISCONNECT": filepath.Join(dir, "disconnect"),
		"JIJM_HC":              gate,
		"JIJM_DOCS":            docs,
		"JIJM_MOBILE":          filepath.Join(dir, "mobile.json"),
		"JIJM_SETTINGS":        filepath.Join(dir, "settings.json"),
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	release := filepath.Join(dir, "release")
	worker := []string{"/bin/sh", "-ec", `while [ ! -f "$1" ]; do sleep 0.1; done
 echo candidate > result
 git add result
 git -c core.hooksPath=/dev/null -c user.name=test -c user.email=test@localhost commit -qm candidate`, "worker", release}
	releaseCheck := filepath.Join(dir, "release-check")
	releaseFinal := filepath.Join(dir, "release-final")
	gatedCheck := func(gate string) []string {
		return []string{"/bin/sh", "-ec", `while [ ! -f "$1" ]; do sleep 0.05; done; test -s result`, "check", gate}
	}
	plan := workflow.Plan{ID: "recover", Repo: repo, Steps: []workflow.Step{
		{ID: "implement", Worker: worker, Check: gatedCheck(releaseCheck)},
		{ID: "accept", Needs: []string{"implement"}, Check: gatedCheck(releaseFinal)},
	}}
	raw, _ := json.Marshal(plan)
	file := filepath.Join(dir, "plan.json")
	write(file, string(raw), 0600)
	cli := func(args ...string) []byte {
		t.Helper()
		var b bytes.Buffer
		if code := run(t.Context(), append([]string{"workflow"}, args...), &b, &b); code != 0 {
			t.Fatalf("workflow %v: %s", args, b.String())
		}
		return b.Bytes()
	}
	cli("submit", file)
	var proc *exec.Cmd
	stop := func(sig os.Signal) {
		t.Helper()
		if proc != nil {
			_ = proc.Process.Signal(sig)
			proc.Wait()
			proc = nil
		}
	}
	start := func() {
		t.Helper()
		proc = exec.Command(binary, "-test.run=^TestHostWorkflowRecoversUnacknowledgedHCLaunch$")
		proc.Env = append(os.Environ(), "JIJM_TEST_WORKFLOW_ROLE=host")
		proc.Dir = dir
		proc.Stderr = os.Stderr
		if err := proc.Start(); err != nil {
			t.Fatal(err)
		}
	}
	var attempt string
	t.Cleanup(func() {
		_ = os.WriteFile(release, nil, 0600)
		_ = os.WriteFile(releaseCheck, nil, 0600)
		_ = os.WriteFile(releaseFinal, nil, 0600)
		_ = os.Remove(filepath.Join(dir, "disconnect.lookup"))
		stop(syscall.SIGTERM)
		if attempt != "" {
			out, _ := exec.Command(realHC, "ls", "--json", "--all", "--label", "jijm.attempt="+attempt).Output()
			var rows struct{ Terminals []hc.Terminal }
			_ = json.Unmarshal(out, &rows)
			for _, row := range rows.Terminals {
				if row.Labels["jijm.attempt"] == attempt {
					if row.State == "live" {
						_ = exec.Command(realHC, "kill", row.Address).Run()
					}
					_ = exec.Command(realHC, "rm", row.Address).Run()
				}
			}
		}
	})
	status := func() reportedWorkflow {
		t.Helper()
		var st reportedWorkflow
		if err := json.Unmarshal(cli("status", plan.ID), &st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	initial := status()
	if initial.ID != plan.ID || initial.Output != "accept" || initial.Dependencies["implement"] == nil || !slices.Equal(initial.Dependencies["accept"], []string{"implement"}) || initial.Steps["implement"].Worker.Freshness != "unconfirmed" || initial.Steps["implement"].Worker.ObservedAtMS != 0 {
		t.Fatalf("initial CLI status: %+v", initial)
	}
	attempt = initial.Steps["implement"].ID
	wait := func(what string, ok func() bool) {
		t.Helper()
		until := time.Now().Add(20 * time.Second)
		for time.Now().Before(until) {
			if ok() {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("timeout %s: %s", what, cli("status", plan.ID))
	}
	start()
	wait("worker launched", func() bool { b, _ := os.ReadFile(received); return len(b) > 0 })
	a := status().Steps["implement"]
	if !a.Dispatched || a.Terminal != "" {
		t.Fatalf("missed unacknowledged window: %+v", a)
	}
	stop(syscall.SIGKILL)
	cli("submit", file)
	start()
	addr, _ := os.ReadFile(received)
	reattached := func() bool {
		a := status().Steps["implement"]
		return a.Terminal == string(addr) && a.State == "running" && a.Worker.Freshness == "last_observed" && a.Worker.State == "live" && a.Worker.ObservedAtMS > 0
	}
	wait("reattach", reattached)
	stop(syscall.SIGKILL)
	before := status().Steps["implement"].Worker
	if before.State != "live" || before.ObservedAtMS == 0 || before.Freshness == "offline" {
		t.Fatalf("missing live crash checkpoint: %+v", before)
	}
	wait("last confirmation ages without a host", func() bool { return status().Steps["implement"].Worker.Freshness == "stale" })
	aged := status().Steps["implement"].Worker
	if aged.ObservedAtMS != before.ObservedAtMS || aged.State != before.State {
		t.Fatalf("stale read changed evidence: %+v", aged)
	}
	start()
	wait("refresh stale sample after restart", reattached)
	cut := filepath.Join(dir, "disconnect")
	write(cut, "down", 0600)
	wait("uncertain worker while disconnected", func() bool {
		a := status().Steps["implement"]
		return a.State == "pending_review" && a.Worker.Freshness == "offline"
	})
	offline := status().Steps["implement"].Worker
	if offline.State != "live" || offline.Source != "hc.list" || offline.ObservedAtMS <= before.ObservedAtMS {
		t.Fatalf("missing last confirmation during cut: %+v", offline)
	}
	write(release, "ok", 0600)
	wait("worker finished while disconnected", func() bool {
		out, err := exec.Command(realHC, "get", "--json", string(addr)).Output()
		var row hc.Terminal
		return err == nil && json.Unmarshal(out, &row) == nil && row.State == "finished"
	})
	if st := status(); st.Delivered != "" || st.Steps["implement"].Worker.ObservedAtMS != offline.ObservedAtMS || st.Steps["implement"].Check != nil || st.Steps["implement"].Candidate != "" {
		t.Fatalf("guessed an offline outcome: %+v", st)
	}
	lookupGate := cut + ".lookup"
	write(lookupGate, "hold", 0600)
	if err := os.Remove(cut); err != nil {
		t.Fatal(err)
	}
	wait("lookup in progress", func() bool {
		o := status().Steps["implement"].Worker
		return o.Freshness == "reconciling" && o.ProbeAtMS >= offline.ObservedAtMS && o.ObservedAtMS == offline.ObservedAtMS
	})
	if err := os.Remove(lookupGate); err != nil {
		t.Fatal(err)
	}
	wait("candidate available before verification finishes", func() bool { return status().Steps["implement"].State == "verifying" })
	verifying := status()
	a = verifying.Steps["implement"]
	if a.Worker.State != "finished" || a.Worker.Freshness != "last_observed" || a.Worker.Source != "hc.list" || a.Worker.ObservedAtMS < offline.ObservedAtMS || a.Worker.FinishedAtMS == 0 || a.Candidate == "" || a.CandidateSource != "worker_head" || a.ReceivedAtMS == 0 || a.Check != nil || verifying.Delivered != "" {
		t.Fatalf("incomplete or premature evidence: %+v", verifying)
	}
	write(releaseCheck, "ok", 0600)
	wait("upstream accepted, output still verifying", func() bool { return status().Steps["accept"].State == "verifying" })
	accepted := status()
	passed := accepted.Steps["implement"].Check
	if passed == nil || !passed.Passed || passed.Commit != a.Candidate || passed.RecordedAtMS < a.ReceivedAtMS || accepted.Delivered != "" || accepted.DeliveryRecordedAtMS != 0 {
		t.Fatalf("acceptance vs delivery: %+v", accepted)
	}
	write(releaseFinal, "ok", 0600)
	wait("dependent verified and delivered", func() bool { return status().Delivered != "" })
	st := status()
	final := st.Steps["accept"]
	if final.Check == nil || !final.Check.Passed || final.CandidateSource != "verified_inputs" || final.Candidate != a.Candidate || final.Check.Commit != st.Delivered || final.Check.RecordedAtMS == 0 || st.DeliveryRecordedAtMS < final.Check.RecordedAtMS {
		t.Fatal(st)
	}
	out, err := exec.Command(realHC, "ls", "--json", "--all", "--label", "jijm.attempt="+attempt).Output()
	if err != nil {
		t.Fatal(err)
	}
	var rows struct{ Terminals []hc.Terminal }
	if err = json.Unmarshal(out, &rows); err != nil || len(rows.Terminals) != 1 || rows.Terminals[0].Address != string(addr) {
		t.Fatalf("actual workers: %s %v", strings.TrimSpace(string(out)), err)
	}
	receipts, _ := filepath.Glob(filepath.Join(docs, "workflows", "*.delivery"))
	if len(receipts) != 1 {
		t.Fatalf("deliveries %v", receipts)
	}
}
