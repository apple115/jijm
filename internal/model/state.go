package model

import (
	"encoding/json"
	"sort"
)

type State struct {
	Seq       uint64
	Terminals map[string]Terminal
}

func EmptyState() State {
	return State{Terminals: make(map[string]Terminal)}
}

func StateFrom(seq uint64, terminals []Terminal) State {
	s := State{Seq: seq, Terminals: make(map[string]Terminal, len(terminals))}
	for _, t := range terminals {
		if t.Address == "" {
			continue
		}
		s.Terminals[t.Address] = cloneTerminal(t)
	}
	return s
}

func (s State) Replace(seq uint64, terminals []Terminal) State {
	return StateFrom(seq, terminals)
}

func (s State) Apply(ev Event) State {
	if s.Terminals == nil {
		s = EmptyState()
	}
	next := State{
		Seq:       ev.Seq,
		Terminals: make(map[string]Terminal, len(s.Terminals)),
	}
	for addr, t := range s.Terminals {
		next.Terminals[addr] = t
	}

	switch ev.Type {
	case "created", "restarted":
		t := Terminal{Address: ev.Terminal}
		if len(ev.Data) > 0 {
			if err := json.Unmarshal(ev.Data, &t); err != nil {
				return s
			}
		}
		if t.Address == "" {
			t.Address = ev.Terminal
		}
		if t.Address == "" {
			return next
		}
		next.Terminals[t.Address] = cloneTerminal(t)

	case "removed":
		delete(next.Terminals, ev.Terminal)

	case "finished", "lost":
		t, ok := next.Terminals[ev.Terminal]
		if !ok {
			return next
		}
		t.State = ev.Type
		var data struct {
			FinishedMS *uint64 `json:"finished_ms"`
			ExitCode   *int32  `json:"exit_code"`
			Reason     *string `json:"reason"`
		}
		if len(ev.Data) > 0 {
			_ = json.Unmarshal(ev.Data, &data)
		}
		if data.FinishedMS != nil {
			t.FinishedMS = data.FinishedMS
		}
		if data.ExitCode != nil {
			t.ExitCode = data.ExitCode
		}
		if data.Reason != nil {
			t.Reason = data.Reason
		}
		next.Terminals[ev.Terminal] = t

	case "status":
		t, ok := next.Terminals[ev.Terminal]
		if !ok {
			return next
		}
		applyStatus(&t, ev.Data)
		next.Terminals[ev.Terminal] = t

	case "turn":
		t, ok := next.Terminals[ev.Terminal]
		if !ok {
			return next
		}
		if turn, ok := decodeUint(ev.Data, "turn"); ok {
			t.Turn = turn
		}
		next.Terminals[ev.Terminal] = t

	case "title":
		t, ok := next.Terminals[ev.Terminal]
		if !ok {
			return next
		}
		if title, ok := decodeString(ev.Data, "title"); ok {
			t.Title = title
		}
		next.Terminals[ev.Terminal] = t

	case "labels":
		t, ok := next.Terminals[ev.Terminal]
		if !ok {
			return next
		}
		if labels, ok := decodeLabels(ev.Data); ok {
			t.Labels = labels
		}
		next.Terminals[ev.Terminal] = t

	case "foreground":
		t, ok := next.Terminals[ev.Terminal]
		if !ok {
			return next
		}
		t.Foreground = append(json.RawMessage(nil), ev.Data...)
		next.Terminals[ev.Terminal] = t

	case "size", "keep":

	default:

	}
	return next
}

func applyStatus(t *Terminal, data json.RawMessage) {
	if len(data) == 0 {
		return
	}
	var wrapper struct {
		Status   *TerminalStatus `json:"status"`
		Reported *bool           `json:"reported"`
	}
	_ = json.Unmarshal(data, &wrapper)
	if wrapper.Status != nil {
		t.Status = wrapper.Status
	} else {
		var direct TerminalStatus
		if err := json.Unmarshal(data, &direct); err == nil && direct != (TerminalStatus{}) {
			t.Status = &direct
		}
	}
	if wrapper.Reported != nil {
		t.Reported = *wrapper.Reported
	}
}

func decodeUint(data json.RawMessage, field string) (uint64, bool) {
	if len(data) == 0 {
		return 0, false
	}
	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal(data, &wrapper); err == nil {
		if raw, ok := wrapper[field]; ok {
			var n uint64
			if json.Unmarshal(raw, &n) == nil {
				return n, true
			}
		}
	}
	var n uint64
	if json.Unmarshal(data, &n) == nil {
		return n, true
	}
	return 0, false
}

func decodeString(data json.RawMessage, field string) (string, bool) {
	if len(data) == 0 {
		return "", false
	}
	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal(data, &wrapper); err == nil {
		if raw, ok := wrapper[field]; ok {
			var s string
			if json.Unmarshal(raw, &s) == nil {
				return s, true
			}
		}
	}
	var s string
	if json.Unmarshal(data, &s) == nil {
		return s, true
	}
	return "", false
}

func decodeLabels(data json.RawMessage) (map[string]string, bool) {
	if len(data) == 0 {
		return nil, false
	}
	var wrapper struct {
		Labels map[string]string `json:"labels"`
	}
	if err := json.Unmarshal(data, &wrapper); err == nil && wrapper.Labels != nil {
		return wrapper.Labels, true
	}
	var labels map[string]string
	if err := json.Unmarshal(data, &labels); err == nil && labels != nil {
		return labels, true
	}
	return nil, false
}

func (s State) Addresses() []string {
	out := make([]string, 0, len(s.Terminals))
	for addr := range s.Terminals {
		out = append(out, addr)
	}
	sort.Strings(out)
	return out
}

func cloneTerminal(t Terminal) Terminal {
	if t.Labels != nil {
		labels := make(map[string]string, len(t.Labels))
		for k, v := range t.Labels {
			labels[k] = v
		}
		t.Labels = labels
	}
	if t.Status != nil {
		status := *t.Status
		t.Status = &status
	}
	if t.Foreground != nil {
		t.Foreground = append(json.RawMessage(nil), t.Foreground...)
	}
	return t
}
