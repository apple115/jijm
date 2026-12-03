package app

import (
	"testing"
)

func TestInspectorTerminalHeadNewTerminalUsesProjectHost(t *testing.T) {
	h, _ := terminalsFocusFixture(t)
	a := h.app
	rec := testRemoteHostRecord(remoteHostTestID, "workspace")
	a.projects[0].HostID = remoteHostTestID
	a.remoteHosts = settingsHostManagerForTest(t, rec)
	a.remoteChats = map[string]*remoteChatLink{remoteHostTestID: {app: a, record: rec, state: remoteChatOnline}}
	on, host, ok := a.newTerminalTargetFor()
	if !ok {
		t.Fatal("the panel found no terminal target")
	}
	if on != "" || host.HostID != remoteHostTestID || host.Label != "workspace" {
		t.Fatalf("panel target = on %q host %+v, want the project's host", on, host)
	}
}

func TestInspectorTerminalHeadNewTerminalFallsBackToHost(t *testing.T) {
	h, _ := terminalsFocusFixture(t)
	a := h.app
	a.hc = nil
	a.shell.rpc = nil
	rec := testRemoteHostRecord(remoteHostTestID, "workspace")
	a.remoteHosts = settingsHostManagerForTest(t, rec)
	a.remoteChats = map[string]*remoteChatLink{remoteHostTestID: {app: a, record: rec, state: remoteChatOnline}}
	on, host, ok := a.newTerminalTargetFor()
	if !ok {
		t.Fatal("the panel found no terminal target")
	}
	if on != "" || host.HostID != remoteHostTestID || host.Label != "workspace" {
		t.Fatalf("panel target = on %q host %+v, want the paired host", on, host)
	}
}

func TestInspectorTerminalHeadNewTerminalUsesHCMachine(t *testing.T) {
	h, _ := terminalsFocusFixture(t)
	a := h.app
	a.projects[0].Machine = "builder"
	on, host, ok := a.newTerminalTargetFor()
	if !ok {
		t.Fatal("the panel found no terminal target")
	}
	if on != "builder" || host.HostID != "" {
		t.Fatalf("panel target = on %q host %+v, want the project's machine", on, host)
	}
}
