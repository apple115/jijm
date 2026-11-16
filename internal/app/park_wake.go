package app

import (
	"encoding/json"
	"fmt"
	"strings"

	"jijm/internal/hc"
)

// A wake is an hc terminal the supervisor parked or started: it carries
// the jijm.chat id it belongs to plus either jijm.wait=1 or jijm.kind.
// When it finishes, is lost, or ends a turn, that chat gets exactly one
// [event] turn naming the address, state and read command. The turn goes
// through sendTurnFor, the same path a typed message takes, so no new RPC,
// daemon or protocol frame is needed (docs/companion.md 6.2, 7).

// wakeEligible reports whether a terminal can wake its chat. jijm.wait=1
// opts a non-worker wait in: a deploy watch, CI, or a long local command.
// jijm.kind marks an agent worker, so its jijm.chat label is its wake
// target and it needs no extra label. A terminal with only jijm.chat opts
// in to neither and stays silent.
func wakeEligible(t hc.Terminal) bool {
	return t.Labels["jijm.wait"] == "1" || strings.TrimSpace(t.Labels["jijm.kind"]) != ""
}

// parkWaitKey is the wake identity: one turn per terminal turn and state.
func parkWaitKey(address string, turn uint64, state string) string {
	return fmt.Sprintf("%s|%d|%s", address, turn, state)
}

// seedParkWakes marks the waits and workers a snapshot already shows as
// finished, lost, or at a turn. A snapshot is baseline only, so a
// wake-eligible terminal that ended while jijm was not watching is not
// replayed. A live process is deliberately not seeded as finished or lost:
// its later event must still wake. Its current turn is seeded so a
// replayed turn event is not news.
func (a *App) seedParkWakes() {
	for _, t := range a.state.Terminals {
		if !wakeEligible(t) {
			continue
		}
		if t.State == "finished" || t.State == "lost" {
			a.parkWoken[parkWaitKey(t.Address, t.Turn, t.State)] = true
		}
		if t.Turn > 0 {
			a.parkWoken[parkWaitKey(t.Address, t.Turn, "turn")] = true
		}
	}
}

// wakeParkedWait turns one finished/lost/turn event for a wake-eligible
// terminal into one event turn in its chat. A non-worker wait opts in with
// jijm.wait=1; an agent worker opts in with jijm.kind, and its jijm.chat is
// the wake target. It runs before the event is applied, so the terminal
// still carries the labels from the snapshot. An unknown chat was deleted;
// a remote chat has no local sidecar, so both are dropped rather than
// queued forever.
func (a *App) wakeParkedWait(ev hc.Event) {
	var (
		turn  uint64 // the turn a turn event ended
		state string // the state a turn event reported, if any
	)
	switch ev.Type {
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
		turn, state = data.Turn, strings.TrimSpace(data.State)
	default:
		return
	}
	t, ok := a.state.Terminals[ev.Terminal]
	if !ok || !wakeEligible(t) {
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
	// previous turn until the event is applied, and would collide with the
	// wake that ended that previous turn.
	key := parkWaitKey(t.Address, t.Turn, ev.Type)
	if ev.Type == "turn" {
		key = parkWaitKey(t.Address, turn, "turn")
	}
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
	// A work chat the bot opened, or any chat registered with chat_watch,
	// receives a durable inbox event instead of an injected [event] turn. The
	// bot's serial worker then decides when to read it (docs/project-bot.md 6,
	// 7). Every other chat keeps the turn-injection behavior below.
	if a.routeParkWakeToBot(c, t, turn, state, ev.Type) {
		return
	}
	if ev.Type == "turn" {
		a.sendTurnFor(c, parkTurnText(t, turn, state), nil, "")
	} else {
		a.sendTurnFor(c, parkEventText(t, ev.Type), nil, "")
	}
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

// parkTurnText reports a worker's turn end. The state is optional: a
// program need not report one, so it is only shown when present.
func parkTurnText(t hc.Terminal, turn uint64, state string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[event] parked wait %s ended turn %d", t.Address, turn)
	if state != "" {
		fmt.Fprintf(&b, " (%s)", state)
	}
	b.WriteString(".")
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
