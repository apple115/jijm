package app

import "testing"

func TestTerminalHostOptionsListThisMachineOnce(t *testing.T) {
	local := remoteHostRecord{
		HostID:      "0123456789abcdef",
		Name:        "本机",
		Kind:        "macos",
		Local:       true,
		Socket:      "/tmp/jijm-local.sock",
		WorkspaceID: "fedcba9876543210",
		DeviceID:    "1111111111111111",
	}
	a := New("")
	a.remoteHosts = settingsHostManagerForTest(t, local, testRemoteHostRecord(remoteHostTestID, "workspace"))
	options := a.terminalHostOptions()
	localCount := 0
	for _, option := range options {
		if option.Label == "本机" {
			localCount++
		}
		if option.HostID == local.HostID {
			t.Fatalf("the local host record is offered as a paired host: %+v", options)
		}
	}
	if localCount != 1 {
		t.Fatalf("本机 is listed %d times: %+v", localCount, options)
	}
	workspace := 0
	for _, option := range options {
		if option.HostID != "" && option.Label == "workspace" {
			workspace++
		}
	}
	if workspace != 1 {
		t.Fatalf("workspace is listed %d times: %+v", workspace, options)
	}
}
