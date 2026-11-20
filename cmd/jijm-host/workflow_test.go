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
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"jijm/internal/hc"
	"jijm/internal/workflow"
)

// proxyHC relays the real hc JSON-RPC protocol, dropping exactly the first
// successful terminal.run reply. The worker already exists in herdr-core.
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
			}
			if json.Unmarshal(scan.Bytes(), &req) == nil && req.Method == "terminal.run" {
				runID.Store(req.ID)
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
	// Keep the unrelated default chat dormant and independent of any
	// developer credentials / installed Claude SDK.
	sidecar := filepath.Join(dir, "idle-sidecar.sh")
	write(sidecar, "while IFS= read -r line; do :; done\n", 0600)
	env := map[string]string{
		"JIJM_NODE":            "/bin/sh",
		"JIJM_SIDECAR":         sidecar,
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
	plan := workflow.Plan{ID: "recover", Repo: repo, Steps: []workflow.Step{
		{ID: "implement", Worker: worker, Check: []string{"test", "-f", "result"}},
		{ID: "accept", Needs: []string{"implement"}, Check: []string{"test", "-s", "result"}},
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
	status := func() workflow.State {
		var st workflow.State
		if err := json.Unmarshal(cli("status", plan.ID), &st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	attempt = status().Steps["implement"].ID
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
	wait("reattach", func() bool {
		a := status().Steps["implement"]
		return a.Terminal == string(addr) && a.State == "running"
	})
	// Cut only this host's two transports. Let hc finish in the gap
	// without publishing an explicit handoff. Only reconciliation with a
	// fresh terminal listing can discover the successful exit and normal HEAD.
	cut := filepath.Join(dir, "disconnect")
	write(cut, "down", 0600)
	wait("uncertain worker while disconnected", func() bool { return status().Steps["implement"].State == "pending_review" })
	write(release, "ok", 0600)
	wait("worker finished while disconnected", func() bool {
		out, err := exec.Command(realHC, "get", "--json", string(addr)).Output()
		var row hc.Terminal
		return err == nil && json.Unmarshal(out, &row) == nil && row.State == "finished"
	})
	if st := status(); st.Delivered != "" || st.Steps["implement"].State != "pending_review" {
		t.Fatalf("guessed an offline outcome: %+v", st)
	}
	if err := os.Remove(cut); err != nil {
		t.Fatal(err)
	}
	wait("dependent verified and delivered", func() bool { return status().Delivered != "" })
	st := status()
	if st.Delivered != st.Steps["accept"].Check.Commit || !st.Steps["accept"].Check.Passed {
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
