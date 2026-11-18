package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"jijm/internal/review"
)

const maxReviewInputBytes = 4 << 20
const defaultReviewTimeout = 3 * time.Minute

// ReviewRequest holds no live file handles or commands. StartReview copies it
// before returning, so a caller can replace its current snapshot safely.
type ReviewRequest struct {
	Task     review.Task           `json:"task"`
	Snapshot review.ReviewSnapshot `json:"snapshot"`
}

type ReviewOptions struct {
	Model       string
	Effort      string
	NodePath    string
	SidecarPath string // existing main.mjs location; review.mjs must be beside it
	Timeout     time.Duration
}

type ReviewEvent struct {
	Task   review.Task    `json:"task"`
	Status string         `json:"status"` // running / completed / failed / canceled
	Result *review.Result `json:"result,omitempty"`
	Error  string         `json:"error,omitempty"`
}

// ReviewJob owns one sidecar and one terminal event. It never touches the
// supervisor's query or a coding worker, and has no automatic retry path.
type ReviewJob struct {
	task     review.Task
	ctx      context.Context
	cancel   context.CancelFunc
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	events   chan ReviewEvent
	done     chan struct{}
	mu       sync.Mutex
	canceled bool
	finished bool
}

func StartReview(ctx context.Context, request ReviewRequest, opts ReviewOptions) (*ReviewJob, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateReviewRequest(request); err != nil {
		return nil, err
	}
	if opts.Effort != "" && !validEffort(opts.Effort) {
		return nil, fmt.Errorf("invalid review effort")
	}
	if opts.Timeout < 0 {
		return nil, fmt.Errorf("review timeout must be positive")
	}
	if opts.Timeout == 0 {
		opts.Timeout = defaultReviewTimeout
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxReviewInputBytes {
		return nil, fmt.Errorf("review snapshot exceeds %d bytes; select a smaller scope", maxReviewInputBytes)
	}
	// Freeze slices and nested hunk lines as well as the top-level value.
	var frozen ReviewRequest
	if err := json.Unmarshal(raw, &frozen); err != nil {
		return nil, err
	}
	main, err := FindSidecar(opts.SidecarPath)
	if err != nil {
		return nil, err
	}
	sidecar, err := filepath.Abs(filepath.Join(filepath.Dir(main), "review.mjs"))
	if err != nil {
		return nil, err
	}
	if !fileExists(sidecar) {
		return nil, fmt.Errorf("%w: review.mjs is missing beside the configured sidecar", ErrUnavailable)
	}
	node, err := FindNode(opts.NodePath)
	if err != nil {
		return nil, err
	}
	jobCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
	cmd := exec.CommandContext(jobCtx, node, sidecar)
	settings, inheritedEffort := settingsEnvForSidecar()
	cmd.Env = reviewEnvironment(withSettingsEnv(cleanEnv(os.Environ()), settings))
	cmd.Stderr = io.Discard // SDK diagnostics may contain credentials; errors use the bounded protocol
	cmd.WaitDelay = 2 * time.Second
	if err := configureReviewProcess(cmd); err != nil {
		cancel()
		return nil, err
	}
	// An empty working directory prevents SDK startup metadata from reading a
	// live Git tree. Frozen source stays on stdin, never in this directory.
	isolationDir, err := os.MkdirTemp("", "jijm-review-")
	if err != nil {
		cancel()
		return nil, fmt.Errorf("create isolated review directory: %w", err)
	}
	started := false
	defer func() {
		if !started {
			_ = os.RemoveAll(isolationDir)
		}
	}()
	cmd.Dir = isolationDir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		stdin.Close()
		return nil, err
	}
	job := &ReviewJob{task: frozen.Task, ctx: jobCtx, cancel: cancel, cmd: cmd, stdin: stdin, events: make(chan ReviewEvent, 2), done: make(chan struct{})}
	// Ask the sidecar to close its SDK first. A bounded kill follows when a
	// broken sidecar cannot acknowledge; the terminal event follows process exit.
	cmd.Cancel = func() error {
		err := signalReviewProcess(cmd, false)
		go func() {
			timer := time.NewTimer(time.Second)
			defer timer.Stop()
			select {
			case <-job.done:
			case <-timer.C:
				_ = signalReviewProcess(cmd, true)
			}
		}()
		return err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		stdin.Close()
		stdout.Close()
		return nil, fmt.Errorf("%w: could not start review sidecar: %v", ErrUnavailable, err)
	}
	// A one-shot review has no picker, so an empty per-review effort inherits
	// the configured environment level at startup. The environment variable
	// itself must not reach the SDK: it would outrank an explicit effort.
	effort := opts.Effort
	if effort == "" {
		effort = inheritedEffort
	}
	// Write asynchronously: a sidecar that never reads stdin must still be
	// cancellable, even with the maximum-size frozen input.
	go func() {
		_ = json.NewEncoder(stdin).Encode(struct {
			Type      string          `json:"type"`
			Request   json.RawMessage `json:"request"`
			Model     string          `json:"model,omitempty"`
			Effort    string          `json:"effort,omitempty"`
			TimeoutMS int64           `json:"timeoutMS"`
		}{"start", raw, opts.Model, effort, opts.Timeout.Milliseconds()})
	}()
	started = true
	go job.read(stdout, frozen.Snapshot)
	return job, nil
}

func validateReviewRequest(request ReviewRequest) error {
	snapshot, task := request.Snapshot, request.Task
	if task.ID == "" || snapshot.ID == "" || task.SnapshotID != snapshot.ID || task.Owner != snapshot.Request.Owner || task.Generation < 0 {
		return fmt.Errorf("review task does not match the snapshot and owner")
	}
	if task.Owner.ProjectID == "" || task.Owner.Repo == "" || task.Owner.Worktree == "" {
		return fmt.Errorf("review requires a fixed project, repository and worktree")
	}
	if snapshot.Request.Mode != review.Workspace && snapshot.Request.Mode != review.Staged && snapshot.Request.Mode != review.Commit && snapshot.Request.Mode != review.Range {
		return fmt.Errorf("unsupported review comparison")
	}
	if len(snapshot.Files) == 0 || len(snapshot.Files) > 512 {
		return fmt.Errorf("review requires between 1 and 512 snapshot files")
	}
	seen := make(map[string]bool)
	for _, file := range snapshot.Files {
		if file.ID == "" || seen[file.ID] {
			return fmt.Errorf("review snapshot has missing or duplicate file identities")
		}
		seen[file.ID] = true
		for _, version := range []review.Version{file.Old, file.New} {
			if version.Complete && !version.Binary && version.Hash != review.Hash(version.Content) {
				return fmt.Errorf("review snapshot content hash is invalid")
			}
		}
	}
	return nil
}

// reviewEnvironment preserves existing auth/model routing without inheriting
// session resume, persistence, plugin or process preload controls.
func reviewEnvironment(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if key == "NODE_OPTIONS" || key == "NODE_PATH" || key == forcedPersistenceEnv || key == effortEnvKey || key == "CLAUDECODE" || strings.HasPrefix(key, "HC_") || strings.HasPrefix(key, "CLAUDE_CODE_RESUME") || key == "CLAUDE_CODE_CHILD_SESSION" || key == "CLAUDE_CODE_SESSION_ID" {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func (job *ReviewJob) Task() review.Task          { return job.task }
func (job *ReviewJob) Events() <-chan ReviewEvent { return job.events }
func (job *ReviewJob) Done() <-chan struct{}      { return job.done }

func (job *ReviewJob) Cancel() {
	job.mu.Lock()
	defer job.mu.Unlock()
	if !job.finished && !job.canceled {
		job.canceled = true
		job.cancel()
	}
}

// populateReviewResult attaches the host's task, schema version and snapshot
// evidence hashes when the sidecar forwarded raw structured_output without
// materializing them in Node.
func populateReviewResult(result *review.Result, task review.Task, snapshot review.ReviewSnapshot) error {
	if result.SchemaVersion == 0 {
		result.SchemaVersion = review.ResultSchemaVersion
	}
	if result.SnapshotID != "" && result.SnapshotID != snapshot.ID {
		return fmt.Errorf("review result belongs to another snapshot")
	}
	result.SnapshotID = ""
	if result.Task == (review.Task{}) {
		result.Task = task
	} else if result.Task != task {
		return fmt.Errorf("review result task differs from the running task")
	}
	for i := range result.Evidence {
		ref := &result.Evidence[i]
		if ref.SnapshotID != "" && ref.SnapshotID != snapshot.ID {
			return fmt.Errorf("evidence %s belongs to another snapshot", ref.ID)
		}
		if ref.ComparisonPart != "" && ref.ComparisonPart != snapshot.Request.Mode {
			return fmt.Errorf("evidence %s belongs to another comparison", ref.ID)
		}
		computed, err := snapshot.Evidence(ref.FileID, ref.Side, ref.StartLine, ref.EndLine)
		if err != nil {
			return fmt.Errorf("evidence %s: %w", ref.ID, err)
		}
		if ref.ContentHash != "" && ref.ContentHash != computed.ContentHash {
			return fmt.Errorf("evidence %s content hash does not match the snapshot", ref.ID)
		}
		if ref.ExcerptHash != "" && ref.ExcerptHash != computed.ExcerptHash {
			return fmt.Errorf("evidence %s excerpt hash does not match the snapshot", ref.ID)
		}
		ref.SnapshotID = snapshot.ID
		ref.ComparisonPart = computed.ComparisonPart
		ref.ContentHash = computed.ContentHash
		ref.ExcerptHash = computed.ExcerptHash
	}
	return nil
}

func (job *ReviewJob) read(stdout io.ReadCloser, snapshot review.ReviewSnapshot) {
	defer close(job.done)
	defer close(job.events)
	defer job.cancel()
	defer job.stdin.Close()
	defer stdout.Close()
	defer os.RemoveAll(job.cmd.Dir)
	job.events <- ReviewEvent{Task: job.task, Status: "running"}
	var terminal *ReviewEvent
	var protocolError error
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), review.MaxResultBytes+4096)
	for scanner.Scan() {
		var frame struct {
			Type   string          `json:"type"`
			Task   review.Task     `json:"task"`
			Result json.RawMessage `json:"result,omitempty"`
			Error  string          `json:"error,omitempty"`
		}
		decoder := json.NewDecoder(strings.NewReader(scanner.Text()))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&frame); err != nil {
			protocolError = fmt.Errorf("invalid review protocol frame: %w", err)
			break
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			protocolError = fmt.Errorf("review protocol frame has trailing data")
			break
		}
		if frame.Task != job.task {
			protocolError = fmt.Errorf("review response belongs to another task, generation or snapshot owner")
			break
		}
		if terminal != nil {
			protocolError = fmt.Errorf("review sidecar sent multiple terminal results")
			break
		}
		event := ReviewEvent{Task: job.task}
		switch frame.Type {
		case "result":
			result, err := review.DecodeResult(frame.Result)
			if err == nil {
				err = populateReviewResult(&result, job.task, snapshot)
			}
			if err == nil {
				err = review.ValidateResult(snapshot, result)
			}
			if err != nil {
				protocolError = err
			} else {
				event.Status, event.Result = "completed", &result
			}
		case "error":
			event.Status, event.Error = "failed", frame.Error
			if event.Error == "" {
				event.Error = "review analysis failed without an error description"
			}
		case "canceled":
			event.Status = "canceled"
		default:
			protocolError = fmt.Errorf("unknown review protocol frame")
		}
		if protocolError != nil {
			break
		}
		terminal = &event
	}
	if err := scanner.Err(); err != nil && protocolError == nil {
		protocolError = fmt.Errorf("review protocol read failed: %w", err)
	}
	if protocolError != nil {
		job.cancel()
	}
	waitErr := job.cmd.Wait()
	// A sidecar may exit before a CLI child that ignored TERM. Reap the
	// remaining dedicated group before publishing any terminal event.
	_ = signalReviewProcess(job.cmd, true)
	job.mu.Lock()
	defer job.mu.Unlock()
	job.finished = true
	final := ReviewEvent{Task: job.task, Status: "failed"}
	switch {
	case job.canceled || errors.Is(job.ctx.Err(), context.Canceled) && protocolError == nil:
		final.Status = "canceled"
	case errors.Is(job.ctx.Err(), context.DeadlineExceeded):
		final.Error = "review analysis timed out; no result was applied"
	case protocolError != nil:
		final.Error = protocolError.Error()
	case terminal != nil && terminal.Status != "completed":
		final = *terminal
	case waitErr != nil:
		final.Error = fmt.Sprintf("review sidecar exited before a usable result (check SDK/CLI availability): %v", waitErr)
	case terminal == nil:
		final.Error = "review sidecar closed without a result"
	default:
		final = *terminal
	}
	job.events <- final
}
