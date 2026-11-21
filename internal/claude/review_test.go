package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/review"
)

func reviewFixture(t *testing.T) (ReviewRequest, review.Result) {
	t.Helper()
	owner := review.Owner{ProjectID: "project", ChatID: "chat", Machine: "remote", Repo: "/captured/repo", Worktree: "/captured/repo"}
	content := "frozen\n"
	snapshot := review.ReviewSnapshot{ID: "snapshot", Request: review.Request{Owner: owner, Mode: review.Workspace}, Files: []review.File{{
		ID: "file", Old: review.Version{Path: "file.go", Content: content, Hash: review.Hash(content), Complete: true},
		New: review.Version{Path: "file.go", Content: content, Hash: review.Hash(content), Complete: true}, PatchComplete: true,
		Hunks: []review.Hunk{{OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1}},
	}}, Coverage: review.Coverage{Complete: true}}
	task := review.Task{ID: "review", SnapshotID: snapshot.ID, Owner: owner, Generation: 1}
	ref, err := snapshot.Evidence("file", review.New, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	result := review.Result{
		SchemaVersion: 1, Task: task,
		Explanations: []review.Explanation{{ID: "explanation", Title: "Behavior", Before: "Before", After: "After", EvidenceIDs: []string{ref.ID}}},
		Findings:     []review.Finding{}, Evidence: []review.ResultEvidence{{EvidenceRef: ref, Path: "file.go", Hunk: 0}},
		Coverage: review.ResultCoverage{Complete: true, ReviewedFileIDs: []string{"file"}, Omitted: []review.Omission{}},
		Errors:   []review.AnalysisError{}, Limitations: []string{},
	}
	return ReviewRequest{Task: task, Snapshot: snapshot}, result
}

func reviewCLIStream(t *testing.T, structured any) string {
	t.Helper()
	initFrame := `{"type":"system","subtype":"init","tools":["StructuredOutput"],"mcp_servers":[]}`
	resRaw, err := json.Marshal(map[string]any{
		"type":              "result",
		"subtype":           "success",
		"is_error":          false,
		"structured_output": structured,
	})
	if err != nil {
		t.Fatal(err)
	}
	return initFrame + "\n" + string(resRaw)
}

func startFakeReview(t *testing.T, request ReviewRequest, body string, timeout time.Duration) *ReviewJob {
	t.Helper()
	return startFakeReviewWith(t, request, body, ReviewOptions{Timeout: timeout}, "")
}

func startFakeReviewWith(t *testing.T, request ReviewRequest, body string, opts ReviewOptions, settings string) *ReviewJob {
	t.Helper()
	directory := t.TempDir()
	fakeBin := filepath.Join(directory, "claude")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	if settings != "" {
		if err := os.WriteFile(filepath.Join(directory, "settings.json"), []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("JIJM_CLAUDE", fakeBin)
	t.Setenv("CLAUDE_CONFIG_DIR", directory)
	job, err := StartReview(context.Background(), request, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		job.Cancel()
		select {
		case <-job.Done():
		case <-time.After(5 * time.Second):
			t.Error("fake review process was not reaped")
		}
	})
	return job
}

func finishFakeReview(t *testing.T, job *ReviewJob) ReviewEvent {
	t.Helper()
	var events []ReviewEvent
	deadline := time.After(5 * time.Second)
	for {
		select {
		case event, ok := <-job.Events():
			if !ok {
				if len(events) != 2 || events[0].Status != "running" {
					t.Fatalf("expected running and one terminal event: %+v", events)
				}
				return events[1]
			}
			events = append(events, event)
		case <-deadline:
			t.Fatal("review event stream did not terminate")
		}
	}
}

func shellQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", "'\"'\"'") + "'"
}

func TestReviewStartUsesInheritedEffort(t *testing.T) {
	request, result := reviewFixture(t)
	stream := reviewCLIStream(t, result)
	for _, test := range []struct {
		name      string
		explicit  string
		inherited string
		want      string
	}{
		{name: "inherited", inherited: "xhigh", want: "xhigh"},
		{name: "explicit wins", explicit: "low", inherited: "xhigh", want: "low"},
		{name: "none"},
	} {
		t.Run(test.name, func(t *testing.T) {
			capture := filepath.Join(t.TempDir(), "args.txt")
			settings := "{}"
			if test.inherited != "" {
				settings = `{"env":{"CLAUDE_CODE_EFFORT_LEVEL":"` + test.inherited + `"}}`
			}
			body := "printf '%s\\n' \"$@\" > " + shellQuote(capture) +
				"\ncat >/dev/null\nprintf '%s\\n' " + shellQuote(stream) + "\n"
			job := startFakeReviewWith(t, request, body, ReviewOptions{Timeout: 3 * time.Second, Effort: test.explicit}, settings)
			if final := finishFakeReview(t, job); final.Status != "completed" {
				t.Fatalf("review failed: %+v", final)
			}
			raw, err := os.ReadFile(capture)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			got := ""
			for i := 0; i+1 < len(lines); i++ {
				if lines[i] == "--effort" {
					got = lines[i+1]
					break
				}
			}
			if got != test.want {
				t.Fatalf("cli --effort = %q, want %q (args=%v)", got, test.want, lines)
			}
		})
	}
}

func TestReviewJobFreezesInputAndValidatesSuccess(t *testing.T) {
	request, result := reviewFixture(t)
	stream := reviewCLIStream(t, result)
	job := startFakeReview(t, request, "cat >/dev/null\nprintf '%s\\n' "+shellQuote(stream)+"\n", 3*time.Second)
	request.Snapshot.Files[0].New.Content = "live file changed\n"
	request.Snapshot.Files[0].Hunks[0].NewStart = 999
	final := finishFakeReview(t, job)
	if final.Status != "completed" || final.Result == nil || final.Error != "" {
		t.Fatalf("frozen result: %+v", final)
	}
	<-job.Done()
	if job.cmd.Dir == request.Snapshot.Request.Owner.Repo {
		t.Fatal("review used a live repository working directory")
	}
	if _, err := os.Stat(job.cmd.Dir); !os.IsNotExist(err) {
		t.Fatalf("review isolation directory was not cleaned: %v", err)
	}
}

func TestReviewJobRejectsExecutableToolsAndErrors(t *testing.T) {
	request, _ := reviewFixture(t)
	for _, tc := range []struct {
		name     string
		body     string
		contains string
	}{
		{
			name:     "executable tool in init",
			body:     `printf '{"type":"system","subtype":"init","tools":["Bash"],"mcp_servers":[]}\n'`,
			contains: "no-tool boundary",
		},
		{
			name:     "mcp server in init",
			body:     `printf '{"type":"system","subtype":"init","tools":[],"mcp_servers":[{"name":"x"}]}\n'`,
			contains: "no-tool boundary",
		},
		{
			name:     "auth error",
			body:     `printf '{"type":"assistant","error":"authentication_failed"}\n'`,
			contains: "authentication unavailable",
		},
		{
			name:     "missing result",
			body:     `exit 0`,
			contains: "without a result",
		},
		{
			name:     "exit failure",
			body:     `exit 7`,
			contains: "exited",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := startFakeReview(t, request, "cat >/dev/null\n"+tc.body+"\n", 3*time.Second)
			final := finishFakeReview(t, job)
			if final.Status != "failed" || final.Result != nil || !strings.Contains(final.Error, tc.contains) {
				t.Fatalf("got %+v, want error containing %q", final, tc.contains)
			}
		})
	}
}

func waitReviewMarker(t *testing.T, marker string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("fixture did not become ready")
}

func TestReviewJobCancellationAndTimeout(t *testing.T) {
	request, _ := reviewFixture(t)
	ready := filepath.Join(t.TempDir(), "ready")
	job := startFakeReview(t, request, "cat >/dev/null\n: > "+shellQuote(ready)+"\nwhile :; do sleep 1; done\n", 3*time.Second)
	waitReviewMarker(t, ready)
	job.Cancel()
	final := finishFakeReview(t, job)
	if final.Status != "canceled" || final.Result != nil {
		t.Fatalf("expected canceled, got %+v", final)
	}

	timedOut := startFakeReview(t, request, "trap '' TERM\nwhile :; do sleep 10; done\n", 80*time.Millisecond)
	finalTO := finishFakeReview(t, timedOut)
	if finalTO.Status != "failed" || !strings.Contains(finalTO.Error, "timed out") {
		t.Fatalf("expected timeout, got %+v", finalTO)
	}
}

func TestReviewJobPopulatesEvidenceHashesFromRawStructuredOutput(t *testing.T) {
	request, _ := reviewFixture(t)
	request.Snapshot.Request.Mode = review.Range
	request.Snapshot.Request.Base = "oldsha"
	request.Snapshot.Request.Target = "newsha"

	rawOutput := map[string]any{
		"snapshotID": request.Snapshot.ID,
		"explanations": []map[string]any{{
			"id": "explanation", "title": "Behavior", "before": "Before", "after": "After",
			"evidenceIDs": []string{"ev-1"},
		}},
		"findings": []map[string]any{},
		"evidence": []map[string]any{{
			"id": "ev-1", "snapshotID": request.Snapshot.ID, "fileID": "file",
			"path": "file.go", "side": "new", "startLine": 1, "endLine": 1, "hunk": 0,
		}},
		"coverage": map[string]any{
			"complete": true, "reviewedFileIDs": []string{"file"}, "omitted": []map[string]any{},
		},
		"errors":      []map[string]any{},
		"limitations": []string{},
	}
	stream := reviewCLIStream(t, rawOutput)
	job := startFakeReview(t, request, "cat >/dev/null\nprintf '%s\\n' "+shellQuote(stream)+"\n", 3*time.Second)
	final := finishFakeReview(t, job)
	if final.Status != "completed" || final.Result == nil {
		t.Fatalf("raw structured_output failed: %+v", final)
	}
	if err := review.ValidateResult(request.Snapshot, *final.Result); err != nil {
		t.Fatalf("ValidateResult failed: %v", err)
	}
}
