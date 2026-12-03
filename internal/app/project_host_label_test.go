package app

import (
	"testing"
	"time"

	"jijm/internal/doc"
)

// TestProjectListCarriesRemoteHostBinding is the regression guard for the
// sidebar's Work row: a project row synced with host_id set and machine
// empty must reach the UI projection with its binding, so the row can name
// the remote host instead of falling back to "local".
func TestProjectListCarriesRemoteHostBinding(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const projectID = "4f46a94b"
	writeTestHost(t, svc, remoteHostTestID, "workspace")

	hlc := doc.HLC{MS: time.Now().Add(-time.Minute).UnixMilli()}
	op, err := doc.NewOp("workspace", "dddddddddddddddd", 1, hlc, "project.upsert", map[string]any{
		"id": projectID, "name": "Work", "path": "/home/apple115/Work",
		"host_id": remoteHostTestID, "created_at": int64(1762764000000),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportWorkspaceOps([]doc.Op{op}); err != nil {
		t.Fatalf("ImportWorkspaceOps: %v", err)
	}

	projects := svc.ProjectList()
	if len(projects) != 1 {
		t.Fatalf("projects = %+v", projects)
	}
	p := projects[0]
	if p.HostID != remoteHostTestID {
		t.Fatalf("project HostID = %q, want %q", p.HostID, remoteHostTestID)
	}
	if p.Machine != "" {
		t.Fatalf("project Machine = %q, want empty for this row", p.Machine)
	}
	if got := projectHostLabel(p, svc.DeviceID(), svc.HostName); got != "workspace" {
		t.Fatalf("projectHostLabel = %q, want the remote host name", got)
	}
}

// TestProjectHostLabel covers the row label's precedence: a named hc machine
// describes where the path lives, a remote binding names the jijm host that
// owns the project, and only a genuinely local project reads "local".
func TestProjectHostLabel(t *testing.T) {
	const (
		localID  = "bbbbbbbbbbbbbbbb"
		remoteID = "cccccccccccccccc"
	)
	nameOf := func(id string) string {
		if id == remoteID {
			return "workspace"
		}
		return ""
	}
	for _, tc := range []struct {
		name string
		p    Project
		want string
	}{
		{"empty binding", Project{}, "local"},
		{"local binding", Project{HostID: localID}, "local"},
		{"local binding with machine", Project{HostID: localID, Machine: "studio"}, "studio"},
		{"remote binding", Project{HostID: remoteID}, "workspace"},
		{"remote binding with machine", Project{HostID: remoteID, Machine: "gpu"}, "gpu"},
		{"unnamed remote binding", Project{HostID: "eeeeeeeeeeeeeeee"}, "eeeeeeeeeeeeeeee"},
	} {
		if got := projectHostLabel(tc.p, localID, nameOf); got != tc.want {
			t.Errorf("%s: projectHostLabel = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// orphanHostTestID is a host the workspace document still names but
// hosts.json no longer lists: the reinstall that left the Work row's
// binding dead.
const orphanHostTestID = "eeeeeeeeeeeeeeee"

// TestProjectHostUnpaired covers the one dead-binding rule: only a remote
// host id missing from the local pairing list is unpaired. An hc machine
// keeps its existing label, and a local or empty binding is never flagged.
func TestProjectHostUnpaired(t *testing.T) {
	const (
		localID  = "bbbbbbbbbbbbbbbb"
		pairedID = "cccccccccccccccc"
	)
	states := []RemoteHostState{{HostID: pairedID, Name: "workspace", Connected: true}}
	for _, tc := range []struct {
		name   string
		p      Project
		states []RemoteHostState
		want   bool
	}{
		{"remote id absent from states", Project{HostID: orphanHostTestID}, states, true},
		{"remote id present in states", Project{HostID: pairedID}, states, false},
		{"paired but offline", Project{HostID: pairedID},
			[]RemoteHostState{{HostID: pairedID, Name: "workspace"}}, false},
		{"local id", Project{HostID: localID}, states, false},
		{"empty host id", Project{}, states, false},
		{"hc machine", Project{HostID: orphanHostTestID, Machine: "studio"}, states, false},
		{"no paired hosts", Project{HostID: pairedID}, nil, true},
	} {
		if got := projectHostUnpaired(tc.p, localID, tc.states); got != tc.want {
			t.Errorf("%s: projectHostUnpaired = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestHostDisplayNamePrefersPairingName covers the one visible host name:
// the name the person chose when pairing wins over the host row the remote
// machine writes for itself, which is the host's own hostname.
func TestHostDisplayNamePrefersPairingName(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const docOnlyHostID = "eeeeeeeeeeeeeeee"
	writeTestHost(t, svc, remoteHostTestID, "apple115")
	writeTestHost(t, svc, docOnlyHostID, "doc-only")

	a := New("")
	a.localDocs = svc
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "workspace"))

	if got := a.hostDisplayName(remoteHostTestID); got != "workspace" {
		t.Fatalf("paired host name = %q, want the pairing name", got)
	}
	if got := a.hostDisplayName(docOnlyHostID); got != "doc-only" {
		t.Fatalf("unpaired host name = %q, want the document row name", got)
	}
	if got := a.hostDisplayName("ffffffffffffffff"); got != "ffffffffffffffff" {
		t.Fatalf("unknown host name = %q, want the id", got)
	}
	if got := a.hostDisplayName(svc.DeviceID()); got != "" {
		t.Fatalf("local host name = %q, want empty", got)
	}
	if got := a.hostDisplayName(""); got != "" {
		t.Fatalf("empty host name = %q, want empty", got)
	}
}
