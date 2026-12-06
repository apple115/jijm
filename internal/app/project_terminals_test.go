package app

import (
	"context"
	"errors"
	"testing"

	"jijm/internal/hc"
	"jijm/internal/host"
)

func TestTerminalPresetResolveCommand(t *testing.T) {
	p := TerminalPreset{
		ID:      "p-agy",
		Name:    "agy",
		Command: "agy",
		HostCommands: map[string]string{
			"linux-dev": "/opt/bin/agy --headless",
		},
	}
	if got := p.ResolveCommand(""); got != "agy" {
		t.Fatalf("local ResolveCommand = %q, want agy", got)
	}
	if got := p.ResolveCommand("other-host"); got != "agy" {
		t.Fatalf("fallback ResolveCommand = %q, want agy", got)
	}
	if got := p.ResolveCommand("linux-dev"); got != "/opt/bin/agy --headless" {
		t.Fatalf("override ResolveCommand = %q", got)
	}
}

func TestProjectTerminalsSidebarSplit(t *testing.T) {
	a := &App{}
	a.terminals.items = []*terminalItem{
		{address: "t1", name: "全局终端", projectID: ""},
		{address: "t2", name: "agy", projectID: "proj-a", presetID: "p-agy"},
		{address: "t3", name: "shell", projectID: "proj-b"},
	}

	globals := a.globalTerminals()
	if len(globals) != 1 || globals[0].address != "t1" {
		t.Fatalf("globalTerminals = %+v, want only t1", globals)
	}
	projA := a.projectTerminalsFor("proj-a")
	if len(projA) != 1 || projA[0].address != "t2" {
		t.Fatalf("projectTerminalsFor(proj-a) = %+v, want only t2", projA)
	}
}

func TestHostProjectTerminalsListRowsBeforeSnapshot(t *testing.T) {
	a := &App{}
	a.post = func(fn func()) { fn() }
	a.terminals.items = []*terminalItem{
		{address: "r1", name: "R1", projectID: "p1", phase: shellExited},
		{address: "rx", name: "RX", projectID: "p2"},
		{address: "rg", name: "RG"},
	}
	a.state.Terminals = map[string]hc.Terminal{
		"t9": {Address: "t9", State: "live", Cwd: "/w", Labels: map[string]string{
			terminalLabel: "1", terminalProjectLabel: "p1", terminalNameLabel: "nine",
		}},
		"t2": {Address: "t2", State: "blocked", Labels: map[string]string{
			terminalLabel: "1", terminalProjectLabel: "p1", terminalNameLabel: "two",
		}},
		"t1": {Address: "t1", State: "live", Labels: map[string]string{
			terminalLabel: "1", terminalProjectLabel: "p2", terminalNameLabel: "other",
		}},
	}

	list, err := a.hostProjectTerminals().ListProjectTerminals(context.Background(), host.ProjectRef{ProjectID: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	want := []host.ProjectTerminalInfo{
		{Address: "r1", ProjectID: "p1", Name: "R1", Status: "exited"},
		{Address: "t2", ProjectID: "p1", Name: "two", Status: "blocked"},
		{Address: "t9", ProjectID: "p1", Name: "nine", Status: "live", Cwd: "/w"},
	}
	if len(list) != len(want) {
		t.Fatalf("list = %+v, want %+v", list, want)
	}
	for i := range want {
		if list[i] != want[i] {
			t.Fatalf("list[%d] = %+v, want %+v", i, list[i], want[i])
		}
	}
}

func TestHostProjectTerminalsRejectCrossProjectAddress(t *testing.T) {
	a := &App{}
	a.post = func(fn func()) { fn() }
	a.state.Terminals = map[string]hc.Terminal{
		"t9": {Address: "t9", State: "live", Labels: map[string]string{
			terminalLabel: "1", terminalProjectLabel: "p1", terminalNameLabel: "nine",
		}},
	}
	b := a.hostProjectTerminals()
	if err := b.RenameProjectTerminal(context.Background(), host.ProjectRef{ProjectID: "p2"}, "t9", "x"); !errors.Is(err, host.ErrUnknownProject) {
		t.Fatalf("rename err = %v, want ErrUnknownProject", err)
	}
	if len(a.cfg.TerminalNames) != 0 {
		t.Fatalf("cross-project rename persisted %+v", a.cfg.TerminalNames)
	}
	if err := b.RenameProjectTerminal(context.Background(), host.ProjectRef{ProjectID: "p1"}, "t9", "renamed"); err != nil {
		t.Fatal(err)
	}
	if rec := a.cfg.TerminalNames["t9"]; rec.Name != "renamed" {
		t.Fatalf("name record = %+v", rec)
	}
}

func TestHostProjectTerminalsStoppedReturnsNotReady(t *testing.T) {
	a := &App{stopping: true}
	a.post = func(fn func()) { fn() }
	if _, err := a.hostProjectTerminals().ListProjectTerminals(context.Background(), host.ProjectRef{ProjectID: "p1"}); !errors.Is(err, host.ErrNotReady) {
		t.Fatalf("list err = %v, want ErrNotReady", err)
	}
}
