package app

import (
	"fmt"
	"strings"

	"jijm/internal/hc"
)

// A wait is a normal hc terminal the supervisor parked: it carries
// jijm.wait=1 and the jijm.chat id it belongs to. When it finishes or is
// lost, that chat gets exactly one [event] turn naming the address, state
// and read command. The turn goes through sendTurnFor, the same path a
// typed message takes, so no new RPC, daemon or protocol frame is needed
// (docs/companion.md 6.2, 7).

// parkWaitKey is the wake identity: one turn per terminal turn and state.
func parkWaitKey(address string, turn uint64, state string) string {
	return fmt.Sprintf("%s|%d|%s", address, turn, state)
}

// seedParkWakes marks the waits a snapshot already shows as finished or
// lost. A snapshot is baseline only, so a wait that ended while jijm was
// not watching is not replayed. Live waits are deliberately not seeded:
// their later finished/lost event must still wake.
func (a *App) seedParkWakes() {
	for _, t := range a.state.Terminals {
		if t.Labels["jijm.wait"] != "1" ||
			(t.State != "finished" && t.State != "lost") {
			continue
		}
		a.parkWoken[parkWaitKey(t.Address, t.Turn, t.State)] = true
	}
}

// wakeParkedWait turns one finished/lost event for a labelled wait into
// one event turn in its chat. It runs before the event is applied, so the
// terminal still carries the labels and last turn from the event. An
// unknown chat was deleted; a remote chat has no local sidecar, so both
// are dropped rather than queued forever.
func (a *App) wakeParkedWait(ev hc.Event) {
	if ev.Type != "finished" && ev.Type != "lost" {
		return
	}
	t, ok := a.state.Terminals[ev.Terminal]
	if !ok || t.Labels["jijm.wait"] != "1" {
		return
	}
	chatID := strings.TrimSpace(t.Labels["jijm.chat"])
	if chatID == "" {
		return
	}
	if t.Address == "" {
		t.Address = ev.Terminal
	}
	key := parkWaitKey(t.Address, t.Turn, ev.Type)
	if a.parkWoken[key] {
		return
	}
	// Mark before the chat lookup: a deleted chat must not wake, and a
	// repeated event must not retry that lookup.
	a.parkWoken[key] = true

	c := a.chatByID(chatID)
	if c == nil || a.chatIsRemote(c) {
		return
	}
	a.sendTurnFor(c, parkEventText(t, ev.Type), nil, "")
}

// parkEventText is self-contained: the turn that parked the wait has
// already ended, so the supervisor may have no other context for it.
func parkEventText(t hc.Terminal, state string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[event] parked wait %s is %s (turn %d).", t.Address, state, t.Turn)
	if name := terminalName(t); name != "" {
		fmt.Fprintf(&b, " Name: %s.", name)
	}
	b.WriteString(" Read the resource first: hc read ")
	b.WriteString(t.Address)
	b.WriteString(" --lines 200. Then decide what to report.")
	return b.String()
}

// terminalName is the optional human name hc keeps for a terminal.
func terminalName(t hc.Terminal) string {
	if t.Name == nil {
		return ""
	}
	return strings.TrimSpace(*t.Name)
}
