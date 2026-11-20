package workflow

import (
	"errors"
	"slices"
	"time"

	"jijm/internal/hc"
)

const lookupTimeout = 10 * time.Second

// Freshness describes access to the worker. State and LastObservedAtMS
// always travel together and only a matching hc response advances them.
type WorkerObservation struct {
	Freshness        string  `json:"freshness"`
	State            string  `json:"state,omitempty"`
	TurnState        string  `json:"turn_state,omitempty"`
	Source           string  `json:"source,omitempty"`
	LastObservedAtMS int64   `json:"last_observed_at_ms,omitempty"`
	ProbeStartedAtMS int64   `json:"probe_started_at_ms,omitempty"`
	FinishedAtMS     *uint64 `json:"finished_at_ms,omitempty"`
}

func (a *Attempt) observation() *WorkerObservation {
	if a.Worker == nil {
		a.Worker = &WorkerObservation{Freshness: "unconfirmed"}
	}
	return a.Worker
}

func (o *WorkerObservation) confirm(t hc.Terminal, source string) {
	o.Freshness = "last_observed"
	o.State = t.State
	o.Source = source
	o.LastObservedAtMS = time.Now().UnixMilli()
	o.FinishedAtMS = t.FinishedMS
	o.TurnState = ""
	if t.Status != nil {
		o.TurnState = t.Status.State
	}
}

func (o *WorkerObservation) unavailable(err error) {
	var rpc *hc.RPCError
	if errors.As(err, &rpc) {
		o.Freshness = "unconfirmed"
		return
	}
	o.Freshness = "offline"
}

func (a *Attempt) receiveCandidate(sha, source string) {
	if a.Candidate == sha {
		return
	}
	a.Candidate = sha
	a.CandidateSource = source
	a.CandidateReceivedAtMS = time.Now().UnixMilli()
	a.Check = nil
}

type StatusReport struct {
	State
	ID           string              `json:"id"`
	Output       string              `json:"output"`
	Dependencies map[string][]string `json:"dependencies"`
}

// Report adds graph edges and ages observations at read time. A killed host
// cannot write an offline transition. Its last live sample or outstanding
// probe must still age out. Never invent observation times for older files.
func Report(root, id string) (StatusReport, error) {
	s, st, err := Status(root, id)
	if err != nil {
		return StatusReport{}, err
	}
	r := StatusReport{State: st, ID: id, Output: s.Output, Dependencies: make(map[string][]string, len(s.Steps))}
	now := time.Now().UnixMilli()
	for _, step := range s.Steps {
		r.Dependencies[step.ID] = append([]string{}, step.Needs...)
		a := st.Steps[step.ID]
		if len(step.Worker) == 0 {
			continue
		}
		obs := a.observation()
		switch obs.Freshness {
		case "reconciling":
			if now-obs.ProbeStartedAtMS > (lookupTimeout + scanInterval).Milliseconds() {
				obs.Freshness = "stale"
			}
		case "last_observed":
			if !slices.Contains([]string{"finished", "removed"}, obs.State) && now-obs.LastObservedAtMS > (lookupTimeout+scanInterval).Milliseconds() {
				obs.Freshness = "stale"
			}
		}
	}
	return r, nil
}
