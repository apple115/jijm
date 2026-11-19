package app

import (
	"fmt"
	"testing"

	"jijm/internal/hc"
)

// projectionFromRun is the terminal hc reports for a spec it already ran.
func projectionFromRun(spec hc.RunSpec, address string) hc.Terminal {
	return hc.Terminal{
		Address: address,
		Name:    strPtr(spec.Name),
		State:   "live",
		Cwd:     spec.Cwd,
		Labels: map[string]string{
			terminalLabel:       "1",
			terminalNameLabel:   spec.Labels[terminalNameLabel],
			terminalHCNameLabel: spec.Name,
		},
	}
}

// TestTerminalProjectionBindsRowStillStarting: hc can list a terminal before
// the Run's reply reaches the row, when the row has no address yet. The
// projection must bind to that row, not adopt a second one for one terminal.
func TestTerminalProjectionBindsRowStillStarting(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	release := h.blockRuns()
	a.newTerminalFromSidebar()
	item := a.terminals.selected
	if item == nil {
		t.Fatal("the + control opened no terminal")
	}
	h.waitRunEntered()
	if len(a.terminals.items) != 1 || item.phase != shellStarting || item.address != "" {
		t.Fatalf("before the reply: %d rows, item %+v", len(a.terminals.items), item)
	}
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 1 {
		t.Fatalf("runs %d, want 1", len(specs))
	}
	if spec := specs[0]; spec.Name != item.hcName || spec.Labels[terminalHCNameLabel] != item.hcName {
		t.Fatalf("spec name %q labels %v, want the row's hc name %q", spec.Name, spec.Labels, item.hcName)
	}

	// hc lists the terminal while the Run's reply is still on its way.
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		projectionFromRun(specs[0], "t41"),
	}})
	if len(a.terminals.items) != 1 || a.terminals.items[0] != item {
		t.Fatalf("the projection claimed a second row: %+v", a.terminals.items)
	}
	if item.address != "t41" || !item.seen {
		t.Fatalf("the starting row did not take the projection: address=%q seen=%v", item.address, item.seen)
	}
	if item.phase != shellStarting {
		t.Fatalf("binding set the phase to %d; only the Run's reply installs the stream", item.phase)
	}

	release()
	h.waitFor("the bound terminal is live", func() bool {
		return item.phase == shellLive && item.conn != nil
	})
	if len(a.terminals.items) != 1 || a.terminals.items[0] != item || item.address != "t41" {
		t.Fatalf("after the reply: %d rows, item %+v", len(a.terminals.items), item)
	}
	if calls := h.attachCalls(); len(calls) != 1 || calls[0].address != "t41" {
		t.Fatalf("attach calls %+v, want one for t41", calls)
	}
}

// TestTerminalProjectionBindsTwoStartingRows: two Runs can be in flight at
// once, and one projection carrying both terminals binds each to its own row.
func TestTerminalProjectionBindsTwoStartingRows(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	release := h.blockRuns()
	a.newTerminalFromSidebar()
	first := a.terminals.selected
	h.waitRunEntered()
	a.newTerminalFromSidebar()
	second := a.terminals.selected
	h.waitRunEntered()

	if len(a.terminals.items) != 2 || a.terminals.items[0] != first || a.terminals.items[1] != second {
		t.Fatalf("rows %+v", a.terminals.items)
	}
	if first.name != "终端 1" || second.name != "终端 2" {
		t.Fatalf("display names %q and %q, want 终端 1 and 终端 2", first.name, second.name)
	}
	if first.hcName != "terminal-1" || second.hcName != "terminal-2" {
		t.Fatalf("hc names %q and %q, want terminal-1 and terminal-2", first.hcName, second.hcName)
	}
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 2 {
		t.Fatalf("runs %d, want 2", len(specs))
	}
	terms := make([]hc.Terminal, 0, len(specs))
	for i, spec := range specs {
		terms = append(terms, projectionFromRun(spec, fmt.Sprintf("t%d", 41+i)))
	}

	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: terms})
	if len(a.terminals.items) != 2 || a.terminals.items[0] != first || a.terminals.items[1] != second {
		t.Fatalf("the projection changed the rows: %+v", a.terminals.items)
	}
	if first.address == "" || second.address == "" || first.address == second.address {
		t.Fatalf("bound addresses %q and %q, want two distinct ones", first.address, second.address)
	}
	for _, item := range []*terminalItem{first, second} {
		if _, ok := a.state.Terminals[item.address]; !ok {
			t.Fatalf("row %q bound to %q, which is not the projection's", item.name, item.address)
		}
	}

	release()
	h.waitFor("both starting terminals are live", func() bool {
		return first.phase == shellLive && second.phase == shellLive
	})
	if first.address == second.address || first.address == "" || second.address == "" {
		t.Fatalf("addresses %q and %q after the replies", first.address, second.address)
	}
	if _, _, _, specs = h.runner.snapshot(); len(specs) != 2 {
		t.Fatalf("the projection started another Run: %d", len(specs))
	}
}

// TestTerminalReplyThenProjectionKeepsOneRow: the ordinary order (reply, then
// projection) stays one row, and adoption itself never duplicates an address.
func TestTerminalReplyThenProjectionKeepsOneRow(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	item := openTerminal(t, h)
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 1 || item.address != "t41" {
		t.Fatalf("runs %d address %q", len(specs), item.address)
	}
	term := projectionFromRun(specs[0], item.address)
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{term}})
	if len(a.terminals.items) != 1 || a.terminals.items[0] != item {
		t.Fatalf("the projection adopted a duplicate: %+v", a.terminals.items)
	}
	if item.phase != shellLive || item.address != "t41" {
		t.Fatalf("the live row changed: %+v", item)
	}
	// Even a direct adoption never adds a second row for one address.
	a.adoptTerminal(term)
	if len(a.terminals.items) != 1 {
		t.Fatalf("adoptTerminal added a duplicate row: %+v", a.terminals.items)
	}
}

// TestTerminalProjectionAfterRestartAdoptsOneRow: after a launch has only hc's
// projection, the same terminal is adopted once, with its display name and its
// Run name intact.
func TestTerminalProjectionAfterRestartAdoptsOneRow(t *testing.T) {
	h := newShellHarness(t)
	h.app.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{{
		Address: "t41",
		Name:    strPtr("terminal-1"),
		State:   "live",
		Cwd:     "/w",
		Labels: map[string]string{
			terminalLabel:       "1",
			terminalNameLabel:   "终端 1",
			terminalHCNameLabel: "terminal-1",
		},
	}}})
	if len(h.app.terminals.items) != 1 {
		t.Fatalf("adopted %d rows, want one: %+v", len(h.app.terminals.items), h.app.terminals.items)
	}
	item := h.app.terminalByAddress("t41")
	if item == nil || item.name != "终端 1" || item.hcName != "terminal-1" || item.phase != shellLive {
		t.Fatalf("adopted row %+v", item)
	}
}

// TestTerminalProjectionOnAnotherMachineDoesNotBind: the same Run name on
// another machine is another terminal; it is adopted, never bound to this
// machine's starting row.
func TestTerminalProjectionOnAnotherMachineDoesNotBind(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	release := h.blockRuns()
	a.newTerminalFromSidebar()
	item := a.terminals.selected
	h.waitRunEntered()
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 1 {
		t.Fatalf("runs %d, want 1", len(specs))
	}
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		projectionFromRun(specs[0], "box/t41"),
	}})
	if item.address != "" {
		t.Fatalf("a remote terminal bound the local row: address=%q", item.address)
	}
	if len(a.terminals.items) != 2 {
		t.Fatalf("rows %+v, want the starting row plus the remote one", a.terminals.items)
	}
	if adopted := a.terminalByAddress("box/t41"); adopted == nil || adopted.host != "box" {
		t.Fatalf("the remote terminal was not adopted: %+v", a.terminals.items)
	}
	release()
	h.waitFor("the local Run is live", func() bool { return item.phase == shellLive })
}
