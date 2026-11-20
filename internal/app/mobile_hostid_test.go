package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMobileSnapshotCarriesStoredHostIDs(t *testing.T) {
	a, c := mobileTestApp(t)
	c.meta.ProjectID = "27caa716"
	c.meta.HostID = "e6963910f70c6a91"
	a.projects = []Project{{
		ID: "27caa716", Name: "ai-task-sync-manager", Path: "/Users/u/Develop/ai-task-sync-manager",
		HostID: "9d7a82a372d11c27",
	}}
	a.projectsLoaded = true

	snapshot := a.Snapshot()
	if len(snapshot.Chats) != 1 || snapshot.Chats[0].HostID != "e6963910f70c6a91" {
		t.Fatalf("chats = %+v, want the stored chat binding", snapshot.Chats)
	}
	if len(snapshot.Projects) != 1 || snapshot.Projects[0].HostID != "9d7a82a372d11c27" {
		t.Fatalf("projects = %+v, want the stored project binding", snapshot.Projects)
	}
}

func TestMobileSnapshotLeavesHostIDEmptyWhenUnbound(t *testing.T) {
	a, _ := mobileTestApp(t)
	a.projects = []Project{{ID: "27caa716", Name: "ai-task-sync-manager", Path: "/code/jijm"}}
	a.projectsLoaded = true

	snapshot := a.Snapshot()
	if len(snapshot.Chats) != 1 || snapshot.Chats[0].HostID != "" {
		t.Fatalf("chats = %+v, want no hostID", snapshot.Chats)
	}
	if len(snapshot.Projects) != 1 || snapshot.Projects[0].HostID != "" {
		t.Fatalf("projects = %+v, want no hostID", snapshot.Projects)
	}
	raw, err := json.Marshal(snapshot.Chats[0])
	if err != nil {
		t.Fatalf("marshal chat summary: %v", err)
	}
	if strings.Contains(string(raw), "hostID") {
		t.Fatalf("an unbound chat carried hostID: %s", raw)
	}
}
