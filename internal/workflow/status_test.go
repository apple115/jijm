package workflow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"jijm/internal/hc"
)

type probeWorkers struct {
	workerTable
	duringLookup func()
}

func (w probeWorkers) ListByLabels(ctx context.Context, labels map[string]string) (hc.ListResult, error) {
	w.duringLookup()
	return w.workerTable.ListByLabels(ctx, labels)
}

func TestReportWorkerFreshnessThroughReconnect(t *testing.T) {
	root := t.TempDir()
	p := Plan{ID: "observations", Repo: repoFixture(t), Steps: []Step{{ID: "build", Worker: []string{"worker"}, Check: []string{"true"}}}}
	submit(t, root, p)
	observation := func(want string) WorkerObservation {
		t.Helper()
		report, err := Report(root, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		obs := report.Steps["build"].Worker
		if obs == nil || obs.Freshness != want {
			t.Fatalf("want %s, got %+v", want, obs)
		}
		return *obs
	}
	if o := observation("unconfirmed"); o.State != "" || o.LastObservedAtMS != 0 {
		t.Fatalf("invented initial observation: %+v", o)
	}
	w := workerTable{dir: root}
	reconcile(t, root, p.ID, w)
	live := observation("last_observed")
	if live.State != "live" || live.Source != "hc.run" || live.LastObservedAtMS == 0 {
		t.Fatal(live)
	}
	assertLastSeen := func(freshness string) {
		t.Helper()
		o := observation(freshness)
		if o.LastObservedAtMS != live.LastObservedAtMS || o.State != live.State || o.Source != live.Source {
			t.Fatalf("changed last confirmation: %+v, want %+v", o, live)
		}
	}
	probe := probeWorkers{w, func() {
		assertLastSeen("reconciling")
		o := current(t, root, p.ID).Steps["build"].Worker
		if o.Freshness != "reconciling" || o.ProbeStartedAtMS < live.LastObservedAtMS {
			t.Fatalf("probe not checkpointed: %+v", o)
		}
	}}
	probe.offline = true
	reconcile(t, root, p.ID, probe)
	assertLastSeen("offline")
	probe.offline = false
	reconcile(t, root, p.ID, probe)
	live = observation("last_observed")
	if live.Source != "hc.list" || live.State != "live" {
		t.Fatal(live)
	}
	a := current(t, root, p.ID).Steps["build"]
	if err := os.Remove(filepath.Join(root, a.ID+".terminal")); err != nil {
		t.Fatal(err)
	}
	reconcile(t, root, p.ID, probe)
	assertLastSeen("unconfirmed")
}

func TestReportAgesPersistedObservationsWithoutHost(t *testing.T) {
	root := t.TempDir()
	p := Plan{ID: "aging", Repo: repoFixture(t), Steps: []Step{{ID: "build", Worker: []string{"worker"}, Check: []string{"true"}}}}
	submit(t, root, p)
	st := current(t, root, p.ID)
	window := lookupTimeout + scanInterval
	for _, tc := range []struct{ name, freshness, state, after string }{
		{"host died after live sample", "last_observed", "live", "stale"},
		{"host died during lookup", "reconciling", "live", "stale"},
		{"confirmed finished", "last_observed", "finished", "last_observed"},
		{"confirmed removed", "last_observed", "removed", "last_observed"},
		{"known outage", "offline", "live", "offline"},
		{"never confirmed", "unconfirmed", "", "unconfirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				now := time.Now().UnixMilli()
				observed := now
				if tc.freshness == "reconciling" {
					observed -= 2 * window.Milliseconds()
				}
				if tc.state == "" {
					observed = 0
				}
				st.Steps["build"].Worker = &WorkerObservation{Freshness: tc.freshness, State: tc.state, LastObservedAtMS: observed, ProbeStartedAtMS: now}
				if err := save(root, p.ID, st); err != nil {
					t.Fatal(err)
				}
				want := func(f string) {
					t.Helper()
					r, err := Report(root, p.ID)
					if err != nil {
						t.Fatal(err)
					}
					o := r.Steps["build"].Worker
					if o.Freshness != f || o.State != tc.state || o.LastObservedAtMS != observed {
						t.Fatalf("want %s at %d, got %+v", f, observed, o)
					}
				}
				want(tc.freshness)
				time.Sleep(window)
				want(tc.freshness)
				time.Sleep(time.Millisecond)
				want(tc.after)
				if got := current(t, root, p.ID).Steps["build"].Worker.Freshness; got != tc.freshness {
					t.Fatalf("read changed journal to %s", got)
				}
			})
		})
	}
}

func TestReportUsesPublishedDeliveryReceipt(t *testing.T) {
	root := t.TempDir()
	s := submit(t, root, Plan{ID: "receipt", Repo: repoFixture(t), Steps: []Step{{ID: "accept", Check: []string{"true"}}}})
	st := current(t, root, s.ID)
	a := st.Steps[s.Output]
	a.State = "accepted"
	a.Candidate = s.Commit
	a.Check = &Result{Commit: s.Commit, Passed: true, RecordedAtMS: 100}
	if err := save(root, s.ID, st); err != nil {
		t.Fatal(err)
	}
	report := func() StatusReport {
		t.Helper()
		r, err := Report(root, s.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := report(); r.Delivered != "" || r.DeliveryRecordedAtMS != 0 {
		t.Fatal("reported delivery based on verification alone")
	}
	receipt := Delivery{Workflow: s.ID, Repository: s.Repository, Commit: s.Commit, RecordedAtMS: 200}
	if err := publish(receipt.path(root), receipt); err != nil {
		t.Fatal(err)
	}
	if r := report(); r.Delivered != receipt.Commit || r.DeliveryRecordedAtMS != receipt.RecordedAtMS {
		t.Fatalf("published receipt missing: %+v", r)
	}
	if current(t, root, s.ID).Delivered != "" {
		t.Fatal("status read acknowledged the delivery")
	}
}

type statusJSON struct {
	Delivered            string `json:"delivered"`
	DeliveryRecordedAtMS int64  `json:"delivery_recorded_at_ms"`
	Steps                map[string]struct {
		Candidate             string `json:"candidate"`
		CandidateSource       string `json:"candidate_source"`
		CandidateReceivedAtMS int64  `json:"candidate_received_at_ms"`
		Worker                struct {
			Freshness    string  `json:"freshness"`
			State        string  `json:"state"`
			ObservedAtMS int64   `json:"last_observed_at_ms"`
			ProbeAtMS    int64   `json:"probe_started_at_ms"`
			FinishedAtMS *uint64 `json:"finished_at_ms"`
		} `json:"worker_observation"`
		Check *struct {
			Commit       string `json:"commit"`
			Passed       bool   `json:"passed"`
			RecordedAtMS int64  `json:"recorded_at_ms"`
		} `json:"check"`
	} `json:"steps"`
}

func TestReportJSONExposesEvidence(t *testing.T) {
	root := t.TempDir()
	s := submit(t, root, Plan{ID: "evidence", Repo: repoFixture(t), Steps: []Step{{ID: "accept", Check: []string{"true"}}}})
	st := current(t, root, s.ID)
	a := st.Steps[s.Output]
	a.State = "accepted"
	a.Candidate = s.Commit
	a.CandidateSource = "worker_head"
	a.CandidateReceivedAtMS = 10
	a.Check = &Result{Commit: s.Commit, Passed: true, RecordedAtMS: 100}
	finished := uint64(30)
	a.Worker = &WorkerObservation{Freshness: "last_observed", State: "finished", Source: "hc.list", LastObservedAtMS: 20, FinishedAtMS: &finished}
	if err := save(root, s.ID, st); err != nil {
		t.Fatal(err)
	}
	receipt := Delivery{Workflow: s.ID, Repository: s.Repository, Commit: s.Commit, RecordedAtMS: 200}
	if err := publish(receipt.path(root), receipt); err != nil {
		t.Fatal(err)
	}
	read := func() (r statusJSON) {
		t.Helper()
		report, err := Report(root, s.ID)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(raw, &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := read()
	step := r.Steps["accept"]
	if step.Worker.Freshness != "last_observed" || step.Worker.ObservedAtMS != 20 || step.Worker.FinishedAtMS == nil || *step.Worker.FinishedAtMS != finished {
		t.Fatalf("worker evidence: %+v", step.Worker)
	}
	if step.Candidate != s.Commit || step.CandidateSource != "worker_head" || step.CandidateReceivedAtMS != 10 {
		t.Fatalf("candidate evidence: %+v", step)
	}
	if step.Check == nil || !step.Check.Passed || step.Check.Commit != s.Commit || step.Check.RecordedAtMS != 100 {
		t.Fatalf("acceptance evidence: %+v", step.Check)
	}
	if r.Delivered != s.Commit || r.DeliveryRecordedAtMS != 200 {
		t.Fatalf("delivery evidence: %+v", r)
	}
	st = current(t, root, s.ID)
	st.Steps[s.Output].Worker.Freshness = "reconciling"
	st.Steps[s.Output].Worker.ProbeStartedAtMS = time.Now().UnixMilli()
	if err := save(root, s.ID, st); err != nil {
		t.Fatal(err)
	}
	probing := read().Steps["accept"].Worker
	if probing.Freshness != "reconciling" || probing.ObservedAtMS != 20 || probing.State != "finished" || probing.ProbeAtMS < probing.ObservedAtMS {
		t.Fatalf("reconciling evidence: %+v", probing)
	}
}

func TestReportRejectsInconsistentDeliveryReceipt(t *testing.T) {
	root := t.TempDir()
	s := submit(t, root, Plan{ID: "corrupt", Repo: repoFixture(t), Steps: []Step{{ID: "accept", Check: []string{"true"}}}})
	st := current(t, root, s.ID)
	a := st.Steps[s.Output]
	a.State = "accepted"
	a.Candidate = s.Commit
	a.Check = &Result{Commit: s.Commit, Passed: true, RecordedAtMS: 100}
	if err := save(root, s.ID, st); err != nil {
		t.Fatal(err)
	}
	path := (Delivery{Repository: s.Repository, Commit: s.Commit}).path(root)
	if err := publish(path, Delivery{Workflow: s.ID, Repository: s.Repository, Commit: strings.Repeat("f", 40), RecordedAtMS: 200}); err != nil {
		t.Fatal(err)
	}
	if _, err := Report(root, s.ID); err == nil {
		t.Fatal("adopted a receipt for a different commit")
	}
	if current(t, root, s.ID).Delivered != "" {
		t.Fatal("status read changed the journal")
	}
}
