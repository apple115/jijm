package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"jijm/internal/hc"
)

type parkWakeTracker struct {
	send  func(chatID, text string) error
	logf  func(msg string, fields map[string]any)
	woken map[string]bool
}

func newParkWakeTracker(send func(chatID, text string) error, logf func(msg string, fields map[string]any)) *parkWakeTracker {
	return &parkWakeTracker{send: send, logf: logf, woken: make(map[string]bool)}
}

func parkWakeEligible(t hc.Terminal) bool {
	return t.Labels["jijm.wait"] == "1" || strings.TrimSpace(t.Labels["jijm.kind"]) != ""
}

func parkWakeKey(address string, turn uint64, state string) string {
	return fmt.Sprintf("%s|%d|%s", address, turn, state)
}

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

func (w *parkWakeTracker) OnEvent(before hc.State, ev hc.Event) {
	switch ev.Type {
	case "created", "restarted", "removed":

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

func parkTerminalName(t hc.Terminal) string {
	if t.Name == nil {
		return ""
	}
	return strings.TrimSpace(*t.Name)
}
