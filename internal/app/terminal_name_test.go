package app

import (
	"testing"

	"jijm/internal/hc"
)

func strPtr(s string) *string { return &s }

// TestTerminalNewGetsLegalHCName: the Run gets a name hc accepts while the row,
// the label it carries and the person's page keep the display name. Two new
// terminals never share a Run name.
func TestTerminalNewGetsLegalHCName(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	first := openTerminal(t, h)
	if first.name != "终端 1" || first.label != "终端 1" {
		t.Fatalf("first terminal name=%q label=%q, want the automatic name", first.name, first.label)
	}
	if !hc.ValidName(first.hcName) {
		t.Fatalf("first terminal hc name %q is not one hc accepts", first.hcName)
	}
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 1 {
		t.Fatalf("runs %d, want 1", len(specs))
	}
	if specs[0].Name != first.hcName || !hc.ValidName(specs[0].Name) {
		t.Fatalf("Run name %q, want the row's legal hc name %q", specs[0].Name, first.hcName)
	}
	if specs[0].Labels[terminalLabel] != "1" || specs[0].Labels[terminalNameLabel] != "终端 1" {
		t.Fatalf("labels %v, want the display name", specs[0].Labels)
	}

	a.leaveTerminalPage()
	second := openTerminal(t, h)
	if second.name != "终端 2" || !hc.ValidName(second.hcName) {
		t.Fatalf("second terminal name=%q hc name=%q", second.name, second.hcName)
	}
	_, _, _, specs = h.runner.snapshot()
	if len(specs) != 2 {
		t.Fatalf("runs %d, want 2", len(specs))
	}
	last := specs[len(specs)-1]
	if !hc.ValidName(last.Name) || last.Name == first.hcName {
		t.Fatalf("consecutive Run names %q and %q, want two legal distinct names", specs[0].Name, last.Name)
	}
	if last.Labels[terminalNameLabel] != "终端 2" {
		t.Fatalf("second Run labels %v", last.Labels)
	}
}

// TestTerminalChineseRenameKeepsLegalHCNameOnRestart: a rename is a display
// name only. The restarted Run keeps the hc name it was created with, so a
// Chinese name never reaches hc.
func TestTerminalChineseRenameKeepsLegalHCNameOnRestart(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	item := openTerminal(t, h)
	before := item.hcName
	if !hc.ValidName(before) {
		t.Fatalf("hc name %q is not one hc accepts", before)
	}
	if !a.renameTerminal(item.key(), "发布") {
		t.Fatal("rename to a Chinese display name was refused")
	}
	if item.name != "发布" || item.label != "终端 1" {
		t.Fatalf("rename name=%q label=%q", item.name, item.label)
	}
	oldAddress := item.address
	a.restartShell(item)
	h.waitFor("the renamed terminal restarts", func() bool {
		return item.phase == shellLive && item.address != "" && item.address != oldAddress
	})
	_, _, _, specs := h.runner.snapshot()
	last := specs[len(specs)-1]
	if last.Name != before || !hc.ValidName(last.Name) {
		t.Fatalf("restarted Run name %q, want %q", last.Name, before)
	}
	if item.name != "发布" {
		t.Fatalf("restart lost the display name: %q", item.name)
	}
	if last.Labels[terminalNameLabel] != "终端 1" {
		t.Fatalf("restarted Run labels %v, want the original label", last.Labels)
	}
}

// TestTerminalAdoptsLegacyHCRunNames: rows an earlier build started (jijm.shell)
// keep the name hc reports when it is legal, and get a fresh legal one when it
// is missing or was written as a display name. Their display names and states
// do not change, and every restart sends a legal name.
func TestTerminalAdoptsLegacyHCRunNames(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	legacy := func(address string, name *string) hc.Terminal {
		return hc.Terminal{
			Address: address,
			Name:    name,
			State:   "live",
			Cwd:     "/w",
			Labels:  map[string]string{shellLabel: "1", shellScopeLabel: "aaaaaaaaaaaaaaaa"},
		}
	}
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		legacy("t3", strPtr("old-build")),
		legacy("t4", nil),
		legacy("t5", strPtr("终端 5")),
	}})
	if len(a.terminals.items) != 3 {
		t.Fatalf("adopted %d rows", len(a.terminals.items))
	}
	// Adoption still numbers them 终端 1..3 in address order.
	for i, want := range []struct {
		address string
		name    string
		hcName  string // empty means generated
	}{
		{"t3", "终端 1", "old-build"},
		{"t4", "终端 2", ""},
		{"t5", "终端 3", ""},
	} {
		item := a.terminals.items[i]
		if item.address != want.address || item.name != want.name || item.phase != shellLive || !item.legacy {
			t.Fatalf("row %d = %+v", i, item)
		}
		if want.hcName != "" && item.hcName != want.hcName {
			t.Fatalf("row %s kept hc name %q, want %q", want.address, item.hcName, want.hcName)
		}
		if !hc.ValidName(item.hcName) {
			t.Fatalf("row %s hc name %q is not one hc accepts", want.address, item.hcName)
		}
	}
	if a.terminalByAddress("t4").hcName == a.terminalByAddress("t5").hcName {
		t.Fatalf("generated hc names collided: %q", a.terminalByAddress("t4").hcName)
	}

	for _, address := range []string{"t3", "t4", "t5"} {
		item := a.terminalByAddress(address)
		hcName, display := item.hcName, item.name
		old := item.address
		a.restartShell(item)
		h.waitFor("the adopted terminal restarts", func() bool {
			return item.phase == shellLive && item.address != "" && item.address != old
		})
		_, _, _, specs := h.runner.snapshot()
		last := specs[len(specs)-1]
		if last.Name != hcName || !hc.ValidName(last.Name) {
			t.Fatalf("%s restarted with Run name %q, want %q", address, last.Name, hcName)
		}
		if item.name != display {
			t.Fatalf("%s restart changed the display name to %q", address, item.name)
		}
	}
}
