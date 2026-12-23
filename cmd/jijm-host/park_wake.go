package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"jijm/internal/hc"
)

// A park wake is an hc terminal the supervisor parked or started: it
// carries the jijm.chat id it belongs to plus either jijm.wait=1 or
// jijm.kind. When it finishes, is lost, or ends a turn, that chat gets
// exactly one [event] turn naming the address, state and read command,
// delivered through ChatRuntime.Send — the same path a typed message
// takes, so no new RPC or protocol frame is needed. The app's UI turns
// that raw text into a parked-event row (chatParkedEventOf); the text
// shape here is the contract with it.
//
// parkWakeTracker is confined to the host loop goroutine: Seed and
// OnEvent are only called from r.post closures in runtime.go.
type parkWakeTracker struct {
	send  func(chatID, text string) error
	logf  func(msg string, fields map[string]any)
	woken map[string]bool
}

func newParkWakeTracker(send func(chatID, text string) error, logf func(msg string, fields map[string]any)) *parkWakeTracker {
	return &parkWakeTracker{send: send, logf: logf, woken: make(map[string]bool)}
}

// wakeEligible reports whether a terminal can wake its chat. jijm.wait=1
// opts a non-worker wait in: a deploy watch, CI, or a long local command.
// jijm.kind marks an agent worker, so its jijm.chat label is its wake
// target and it needs no extra label. A terminal with only jijm.chat
// opts in to neither and stays silent.
func parkWakeEligible(t hc.Terminal) bool {
	return t.Labels["jijm.wait"] == "1" || strings.TrimSpace(t.Labels["jijm.kind"]) != ""
}

func parkWakeKey(address string, turn uint64, state string) string {
	return fmt.Sprintf("%s|%d|%s", address, turn, state)
}

// Seed marks the waits and workers a snapshot already shows as finished,
// lost, or at a turn. A snapshot is baseline only, so a wake-eligible
// terminal that ended while the host was not watching is not replayed.
// A live terminal is deliberately not seeded as finished or lost: its
// later event must still wake. Its current turn is seeded so a replayed
// turn event is not news.
func (w *parkWakeTracker) Seed(state hc.State) {
	for _, t := range state.Terminals {
		if !parkWakeEligible(t) {
			continue
		}
		if t.State == "finished" || t.State == "lost" {
			w.woken[parkWakeKey(t.Address, t.Turn, t.State)] = true
		}
		if t.Turn > 0 {
			w.woken[parkWakeKey(t.Address, t.Turn, "turn")] = true
		}
	}
}

// OnEvent turns one finished/lost/turn event for a wake-eligible
// terminal into one event turn in its chat. before is the terminal set
// before ev was applied, so the terminal still carries the labels from
// the snapshot. A chat the label names that no longer exists has nowhere
// to wake: the wake is marked spent before the send, so a repeated
// event does not retry it.
func (w *parkWakeTracker) OnEvent(before hc.State, ev hc.Event) {
	switch ev.Type {
	case "created", "restarted", "removed":
		// A later terminal may reuse this address; its wakes are news.
		w.forget(ev)
		return
	case "finished", "lost":
	case "turn":
		var data struct {
			Turn  uint64 `json:"turn"`
			State string `json:"state"`
		}
		if len(ev.Data) > 0 {
			_ = json.Unmarshal(ev.Data, &data)
		}
		if data.Turn == 0 {
			return
		}
		w.wake(before, ev, data.Turn, strings.TrimSpace(data.State))
		return
	default:
		return
	}
	w.wake(before, ev, 0, "")
}

func (w *parkWakeTracker) wake(before hc.State, ev hc.Event, turn uint64, state string) {
	t, ok := before.Terminals[ev.Terminal]
	if !ok || !parkWakeEligible(t) {
		return
	}
	chatID := strings.TrimSpace(t.Labels["jijm.chat"])
	if chatID == "" {
		return
	}
	if t.Address == "" {
		t.Address = ev.Terminal
	}
	// A turn wake must key on the event's turn: t.Turn is still the
	// previous turn until the event is applied, and would collide with
	// the wake that ended that previous turn.
	key := parkWakeKey(t.Address, t.Turn, ev.Type)
	text := parkWakeEventText(t, ev.Type)
	if ev.Type == "turn" {
		key = parkWakeKey(t.Address, turn, "turn")
		text = parkWakeTurnText(t, turn, state)
	}
	if w.woken[key] {
		return
	}
	w.woken[key] = true
	if w.send == nil {
		return
	}
	if err := w.send(chatID, text); err != nil && w.logf != nil {
		w.logf("park wake send failed", map[string]any{
			"chat": chatID, "terminal": t.Address, "event": ev.Type, "error": err.Error(),
		})
	}
}

func (w *parkWakeTracker) forget(ev hc.Event) {
	address := strings.TrimSpace(ev.Terminal)
	if address == "" {
		var data struct {
			Address string `json:"address"`
		}
		if len(ev.Data) > 0 {
			_ = json.Unmarshal(ev.Data, &data)
		}
		address = strings.TrimSpace(data.Address)
	}
	if address == "" {
		return
	}
	prefix := address + "|"
	for key := range w.woken {
		if strings.HasPrefix(key, prefix) {
			delete(w.woken, key)
		}
	}
}

// parkWakeEventText is self-contained: the turn that parked the wait has
// already ended, so the supervisor may have no other context for it.
func parkWakeEventText(t hc.Terminal, state string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[event] parked wait %s is %s (turn %d).", t.Address, state, t.Turn)
	if name := parkTerminalName(t); name != "" {
		fmt.Fprintf(&b, " Name: %s.", name)
	}
	b.WriteString(" Read the resource first: hc read ")
	b.WriteString(t.Address)
	b.WriteString(" --lines 200. Then decide what to report.")
	return b.String()
}

// parkWakeTurnText reports a worker's turn end. The state is optional: a
// program need not report one, so it is only shown when present.
func parkWakeTurnText(t hc.Terminal, turn uint64, state string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[event] parked wait %s ended turn %d", t.Address, turn)
	if state != "" {
		fmt.Fprintf(&b, " (%s)", state)
	}
	b.WriteString(".")
	if name := parkTerminalName(t); name != "" {
		fmt.Fprintf(&b, " Name: %s.", name)
	}
	b.WriteString(" Read the resource first: hc read ")
	b.WriteString(t.Address)
	b.WriteString(" --lines 200. Then decide what to report.")
	return b.String()
}

// parkTerminalName is the optional human name hc keeps for a terminal.
func parkTerminalName(t hc.Terminal) string {
	if t.Name == nil {
		return ""
	}
	return strings.TrimSpace(*t.Name)
}
