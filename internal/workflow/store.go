// Package workflow runs durable, host-local Git delivery plans. Plans are
// submitted by a trusted local caller. Worker and check arguments have the
// same authority as a command that caller runs on the host.
package workflow

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"jijm/internal/fsutil"
)

type Plan struct {
	ID    string `json:"id"`
	Repo  string `json:"repo"`
	Base  string `json:"base,omitempty"`
	Steps []Step `json:"steps"`
}

type Step struct {
	ID     string   `json:"id"`
	Needs  []string `json:"needs,omitempty"`
	Worker []string `json:"worker,omitempty"`
	Check  []string `json:"check"`
}

// Submission pins the base and allocates a namespace once, including across
// simultaneous submissions of the same plan.
type Submission struct {
	Plan
	Commit     string `json:"base_commit"`
	Token      string `json:"token"`
	Repository string `json:"repository"` // canonical common Git directory
	Output     string `json:"output"`
}

type Attempt struct {
	ID                    string             `json:"attempt"`
	Worker                *WorkerObservation `json:"worker_observation,omitempty"`
	CandidateSource       string             `json:"candidate_source,omitempty"`
	CandidateReceivedAtMS int64              `json:"candidate_received_at_ms,omitempty"`
	State                 string             `json:"state"`
	Detail                string             `json:"detail,omitempty"`
	Input                 string             `json:"input,omitempty"`
	Dispatched            bool               `json:"dispatch_intent,omitempty"`
	Terminal              string             `json:"terminal,omitempty"`
	Candidate             string             `json:"candidate,omitempty"`
	Check                 *Result            `json:"check,omitempty"`
}

type Result struct {
	RecordedAtMS int64  `json:"recorded_at_ms,omitempty"`
	Commit       string `json:"commit"`
	Passed       bool   `json:"passed"`
	Detail       string `json:"detail,omitempty"`
}

type State struct {
	DeliveryRecordedAtMS int64               `json:"delivery_recorded_at_ms,omitempty"`
	Steps                map[string]*Attempt `json:"steps"`
	Delivered            string              `json:"delivered,omitempty"`
}

type Delivery struct {
	RecordedAtMS int64  `json:"recorded_at_ms,omitempty"`
	Repository   string `json:"repository"`
	Commit       string `json:"commit"`
	Workflow     string `json:"workflow"`
}

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func (p Plan) same(other Plan) bool {
	return p.ID == other.ID && p.Base == other.Base && p.Repo == other.Repo &&
		slices.EqualFunc(p.Steps, other.Steps, func(a, b Step) bool {
			return a.ID == b.ID && slices.Equal(a.Needs, b.Needs) && slices.Equal(a.Worker, b.Worker) && slices.Equal(a.Check, b.Check)
		})
}

func (p Plan) validate() (string, error) {
	if !validID.MatchString(p.ID) || !filepath.IsAbs(p.Repo) || len(p.Steps) == 0 {
		return "", errors.New("a workflow requires an id, an absolute repo and at least one step")
	}
	byID := map[string]Step{}
	used := map[string]bool{}
	for _, s := range p.Steps {
		if !validID.MatchString(s.ID) || byID[s.ID].ID != "" {
			return "", fmt.Errorf("invalid or duplicate step %q", s.ID)
		}
		if len(s.Check) == 0 || strings.TrimSpace(s.Check[0]) == "" {
			return "", fmt.Errorf("step %q needs a check command", s.ID)
		}
		if len(s.Worker) > 0 && strings.TrimSpace(s.Worker[0]) == "" {
			return "", fmt.Errorf("empty worker command for step %q", s.ID)
		}
		byID[s.ID] = s
	}
	visiting := map[string]bool{}
	complete := map[string]bool{}
	var visit func(string) error
	visit = func(id string) error {
		if complete[id] {
			return nil
		}
		s, ok := byID[id]
		if !ok || visiting[id] {
			return fmt.Errorf("unknown or cyclic dependency %q", id)
		}
		visiting[id] = true
		for _, dep := range s.Needs {
			used[dep] = true
			if err := visit(dep); err != nil {
				return err
			}
		}
		complete[id] = true
		return nil
	}
	var output string
	for id := range byID {
		if err := visit(id); err != nil {
			return "", err
		}
	}
	for id := range byID {
		if !used[id] {
			if output != "" {
				return "", errors.New("plan needs one final step depending on all branches")
			}
			output = id
		}
	}
	return output, nil
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Publish fully flushed bytes without replacing an existing name. Both the
// winner and a caller observing the winner flush the directory before ack.
func publish(path string, v any) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".publish-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err != nil {
		return err
	}
	if ce != nil {
		return ce
	}
	if err = os.Link(f.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return syncDir(dir)
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func Submit(ctx context.Context, root string, p Plan) (Submission, error) {
	var saved Submission
	output, err := p.validate()
	if err != nil {
		return saved, err
	}
	p.Repo, err = filepath.EvalSymlinks(filepath.Clean(p.Repo))
	if err != nil {
		return saved, err
	}
	if p.Base == "" {
		p.Base = "HEAD"
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return saved, err
	}
	if err = syncDir(filepath.Dir(root)); err != nil {
		return saved, err
	}
	path := filepath.Join(root, p.ID+".plan")
	existing := func() (Submission, error) {
		err := readJSON(path, &saved)
		if err == nil && !saved.Plan.same(p) {
			err = fmt.Errorf("workflow %q already has a different plan", p.ID)
		}
		if err == nil {
			err = syncDir(root)
		}
		return saved, err
	}
	if s, err := existing(); !errors.Is(err, os.ErrNotExist) {
		return s, err
	}
	common, err := git(ctx, p.Repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return saved, err
	}
	common, err = filepath.EvalSymlinks(common)
	if err != nil {
		return saved, err
	}
	base, err := git(ctx, p.Repo, "rev-parse", "--verify", "--end-of-options", p.Base+"^{commit}")
	if err != nil {
		return saved, err
	}
	// Pin even an otherwise unreachable starting commit until the workflow is
	// finished. A losing submitter must never overwrite the winner's base.
	if _, err = git(ctx, p.Repo, "update-ref", "refs/jijm/bases/"+base, base); err != nil {
		return saved, err
	}
	token := rand.Text()
	if err = publish(path, Submission{Plan: p, Commit: base, Token: token, Repository: common, Output: output}); err != nil {
		return saved, err
	}
	return existing()
}

func initial(s Submission) State {
	st := State{Steps: make(map[string]*Attempt)}
	for _, step := range s.Steps {
		sum := sha256.Sum256([]byte(s.Token + "/" + step.ID))
		st.Steps[step.ID] = &Attempt{ID: fmt.Sprintf("wf-%x", sum[:12]), State: "queued"}
	}
	return st
}

func Status(root, id string) (Submission, State, error) {
	var s Submission
	var st State
	if !validID.MatchString(id) {
		return s, st, errors.New("invalid workflow id")
	}
	if err := readJSON(filepath.Join(root, id+".plan"), &s); err != nil {
		return s, st, err
	}
	output, err := s.Plan.validate()
	if err != nil {
		return s, st, err
	}
	if s.ID != id || s.Output != output || s.Token == "" || s.Commit == "" || !filepath.IsAbs(s.Repository) {
		return s, st, fmt.Errorf("invalid saved submission %q", id)
	}
	st = initial(s)
	var stored State
	err = readJSON(filepath.Join(root, id+".state"), &stored)
	if errors.Is(err, os.ErrNotExist) {
		return s, st, nil
	}
	if err != nil {
		return s, st, err
	}
	for k, a := range st.Steps {
		step := stored.Steps[k]
		if step == nil || step.ID != a.ID || (step.Dispatched && step.Input == "") ||
			(step.Check != nil && (step.Candidate == "" || step.Candidate != step.Check.Commit)) {
			return s, st, fmt.Errorf("invalid saved attempt for %s", k)
		}
	}
	if sha := stored.Delivered; sha != "" {
		check := stored.Steps[s.Output].Check
		if check == nil || !check.Passed || check.Commit != sha {
			return s, st, errors.New("delivery without a matching acceptance result")
		}
	}
	return s, stored, nil
}

func save(root, id string, st State) error {
	data, err := fsutil.EncodeJSON(st)
	if err != nil {
		return err
	}
	path := filepath.Join(root, id+".state")
	old, err := os.ReadFile(path)
	if err == nil && bytes.Equal(old, data) {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = fsutil.WriteFileAtomic(path, data, fsutil.AtomicWriteOptions{}); err != nil {
		return err
	}
	return syncDir(root)
}
