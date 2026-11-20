package workflow

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"jijm/internal/hc"
)

type Workers interface {
	ListByLabels(context.Context, map[string]string) (hc.ListResult, error)
	Run(context.Context, hc.RunSpec) (hc.RunResult, error)
}

func review(a *Attempt, reason string) {
	a.State = "pending_review"
	a.Detail = reason
}

// Reconcile only performs effects while holding the workflow's owner lock.
// The kernel releases it on process death. In particular it covers the
// entire read-intent-launch-receipt sequence, not just the state file write.
func Reconcile(ctx context.Context, root, id string, workers Workers) error {
	return reconcileWithCheck(ctx, root, id, workers, check)
}

type checkCommand func(context.Context, string, string, string, string, []string) (*Result, error)

func reconcileWithCheck(ctx context.Context, root, id string, workers Workers, verify checkCommand) error {
	if !validID.MatchString(id) {
		return errors.New("invalid workflow id")
	}
	lock, err := os.OpenFile(filepath.Join(root, id+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	} else if err != nil {
		return err
	}
	s, st, err := Status(root, id)
	if err != nil {
		return err
	}
	if final := st.Steps[s.Output]; final.Check != nil && final.Check.Passed {
		return deliver(root, s, st)
	}
	for _, step := range s.Steps {
		if err = ctx.Err(); err != nil {
			return err
		}
		a := st.Steps[step.ID]
		if a.Check != nil && a.Check.Passed {
			continue
		}
		if !dependenciesPassed(st, step) {
			continue
		}
		if a.Input == "" {
			sha, err := stepInput(ctx, s, step, st)
			if err != nil {
				review(a, err.Error())
				if err = save(root, id, st); err != nil {
					return err
				}
				continue
			}
			a.Input = sha
			if _, err = git(ctx, s.Repository, "update-ref", "refs/jijm/inputs/"+a.ID, sha); err != nil {
				return err
			}
			if err = save(root, id, st); err != nil {
				return err
			}
		}
		if err = advance(ctx, root, s, step, st, workers, verify); err != nil {
			return err
		}
		if err = save(root, id, st); err != nil {
			return err
		}
	}
	final := st.Steps[s.Output]
	if final.Check == nil || !final.Check.Passed {
		return nil
	}
	return deliver(root, s, st)
}

// The receipt is a separate atomic boundary. A replay after publication
// acknowledges the existing receipt without running the final check again.
func deliver(root string, s Submission, st State) error {
	final := st.Steps[s.Output]
	d := Delivery{Repository: s.Repository, Commit: final.Check.Commit, Workflow: s.ID}
	key := sha256.Sum256([]byte(d.Repository + "\x00" + d.Commit))
	path := filepath.Join(root, fmt.Sprintf("%x.delivery", key))
	var receipt Delivery
	err := readJSON(path, &receipt)
	if errors.Is(err, os.ErrNotExist) {
		d.RecordedAtMS = time.Now().UnixMilli()
		if err = publish(path, d); err != nil {
			return err
		}
		err = readJSON(path, &receipt)
	}
	if err != nil {
		return err
	}
	if receipt.Commit != d.Commit || receipt.Repository != d.Repository {
		return errors.New("inconsistent delivery receipt")
	}
	if st.Delivered == d.Commit {
		return nil
	}
	if err := syncDir(root); err != nil {
		return err
	}
	st.Delivered = d.Commit
	st.DeliveryRecordedAtMS = receipt.RecordedAtMS
	return save(root, s.ID, st)
}

func dependenciesPassed(st State, s Step) bool {
	for _, id := range s.Needs {
		result := st.Steps[id].Check
		if result == nil || !result.Passed {
			return false
		}
	}
	return true
}

func advance(ctx context.Context, root string, s Submission, step Step, st State, workers Workers, verify checkCommand) error {
	a := st.Steps[step.ID]
	if len(step.Worker) == 0 {
		a.receiveCandidate(a.Input, "verified_inputs")
	} else if a.Candidate == "" || (a.Check != nil && !a.Check.Passed) {
		if err := collectOrDispatch(ctx, root, s, step, st, workers); err != nil {
			return err
		}
	}
	if a.Candidate == "" || (a.Check != nil && a.Check.Commit == a.Candidate) {
		return nil
	}
	// Persist the immutable candidate before running the repeatable acceptance
	// command. An interrupted check resumes against this SHA even if HEAD moves.
	if _, err := git(ctx, s.Repository, "update-ref", "refs/jijm/candidates/"+a.ID, a.Candidate); err != nil {
		return err
	}
	a.State = "verifying"
	a.Detail = ""
	if err := save(root, s.ID, st); err != nil {
		return err
	}
	result, err := verify(ctx, s.Repository, root, a.ID, a.Candidate, step.Check)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		review(a, err.Error())
		return nil
	}
	result.RecordedAtMS = time.Now().UnixMilli()
	a.Check = result
	if result.Passed {
		a.State = "accepted"
	} else {
		a.State = "failed"
		a.Detail = result.Detail
	}
	return nil
}

func collectOrDispatch(ctx context.Context, root string, s Submission, step Step, st State, workers Workers) error {
	a := st.Steps[step.ID]
	dir := filepath.Join(root, "work", a.ID)
	// A TUI may commit several times before finishing. Only an explicit
	// handoff or a confirmed end of work promotes its HEAD to a candidate.
	ref := "refs/jijm/offers/" + a.ID
	sha, err := git(ctx, s.Repository, "for-each-ref", "--format=%(objectname) %(refname)", ref)
	if err != nil {
		review(a, err.Error())
		return nil
	}
	for _, line := range strings.Split(sha, "\n") {
		object, name, _ := strings.Cut(line, " ")
		if name == ref {
			return candidate(ctx, s, a, object, "git_offer")
		}
	}
	obs := a.observation()
	if workers == nil {
		obs.Freshness = "offline"
		review(a, "hc unavailable")
		return nil
	}
	labels := map[string]string{"jijm.workflow": s.ID, "jijm.step": step.ID, "jijm.attempt": a.ID, "jijm.run": a.ID}
	obs.Freshness = "reconciling"
	obs.ProbeStartedAtMS = time.Now().UnixMilli()
	if err := save(root, s.ID, st); err != nil {
		return err
	}
	rpc, cancel := context.WithTimeout(ctx, lookupTimeout)
	rows, listErr := workers.ListByLabels(rpc, labels)
	cancel()
	if listErr != nil {
		obs.unavailable(listErr)
		review(a, listErr.Error())
		return nil
	}
	obs.Freshness = "unconfirmed"
	switch len(rows.Terminals) {
	case 0:
		if a.Dispatched {
			review(a, "no matching terminal for recorded dispatch; outcome unknown")
			return nil
		}
	case 1:
		t := rows.Terminals[0]
		if t.Labels["jijm.attempt"] != a.ID || (a.Terminal != "" && a.Terminal != t.Address) {
			review(a, "terminal identity mismatch")
			return nil
		}
		a.Dispatched = true
		a.Terminal = t.Address
		obs.confirm(t, "hc.list")
		finished := t.State == "finished" && t.ExitCode != nil && *t.ExitCode == 0
		turnDone := t.State == "live" && t.Status != nil && t.Status.State == "done"
		if finished || turnDone {
			head, err := git(ctx, s.Repository, "rev-parse", "--verify", "refs/heads/"+branch(a)+"^{commit}")
			if err != nil {
				review(a, err.Error())
				return nil
			}
			if head != a.Input {
				return candidate(ctx, s, a, head, "worker_head")
			}
		}
		if a.Check != nil {
			a.State = "failed"
			a.Detail = a.Check.Detail
			return nil
		}
		if t.State == "live" {
			a.State = "running"
			a.Detail = ""
			return nil
		}
		if t.State == "finished" {
			a.State = "failed"
			a.Detail = "worker exited without publishing a successful candidate"
			return nil
		}
		review(a, "terminal "+t.State+" without a candidate commit")
		return nil
	default:
		review(a, "multiple terminals match this attempt")
		return nil
	}
	if err := ensureWorkerTree(ctx, s.Repository, dir, a); err != nil {
		review(a, err.Error())
		return nil
	}
	a.Dispatched = true
	a.State = "dispatching"
	a.Detail = ""
	if err := save(root, s.ID, st); err != nil {
		return err
	}
	rpc, cancel = context.WithTimeout(ctx, 60*time.Second)
	t, err := workers.Run(rpc, hc.RunSpec{Name: a.ID, Env: map[string]string{"JIJM_CANDIDATE_REF": ref}, Labels: labels, Cwd: dir, Argv: step.Worker, NoParent: true})
	cancel()
	if err != nil {
		// hc only returns ErrNotConnected here if it had no RPC connection
		// and never wrote the request. All other transport errors are ambiguous.
		if errors.Is(err, hc.ErrNotConnected) {
			a.Dispatched = false
		}
		obs.unavailable(err)
		review(a, err.Error())
		return nil
	}
	obs.confirm(t.Terminal, "hc.run")
	a.Terminal = t.Address
	a.State = "running"
	return nil
}

// An explicit ref may point to a tag or a non-commit object. Pin only a
// verified commit containing all input commits for this attempt.
func candidate(ctx context.Context, s Submission, a *Attempt, object, source string) error {
	sha, err := git(ctx, s.Repository, "rev-parse", "--verify", object+"^{commit}")
	if err != nil {
		review(a, err.Error())
		return nil
	}
	included, err := ancestor(ctx, s.Repository, a.Input, sha)
	if err != nil {
		return err
	}
	if !included {
		review(a, "candidate does not descend from accepted inputs")
		return nil
	}
	a.receiveCandidate(sha, source)
	return nil
}
