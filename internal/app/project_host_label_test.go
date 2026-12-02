package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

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

func TestSidebarRemoteBoundProjectShowsHostName(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "workspace"))
	a.projects = []Project{
		{ID: "p2", Name: "Work", HostID: remoteHostTestID, Path: "/home/apple115/Work"},
		{ID: "p1", Name: "jijm", Path: "/code/jijm"},
	}
	a.projectsLoaded = true
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()

	card, ok := tt.Find("sidebar bots section")
	if !ok {
		t.Fatalf("the BOTS section is missing: %q", tt.Texts())
	}
	host, ok := tt.Find("bot card host workspace")
	if !ok {
		t.Fatalf("the remote host name is missing: %q", tt.Texts())
	}
	if host.Y < card.Y-0.5 || host.Y+host.H > card.Y+card.H+0.5 {
		t.Fatalf("host text %+v is outside the Bot card %+v", host, card)
	}
	// The local project says nothing: the card never prints a local chip.
	if chip, ok := tt.Find("local"); ok && chip.Y >= card.Y && chip.Y+chip.H <= card.Y+card.H {
		t.Fatalf("the remote-bound project renders the local chip: %+v", chip)
	}
}

func TestSidebarProjectChatOmitsSharedHost(t *testing.T) {
	settingsFile(t)
	const otherHostID = "cccccccccccccccc"
	a := New("")
	a.remoteHosts = settingsHostManagerForTest(t,
		testRemoteHostRecord(remoteHostTestID, "workspace"), testRemoteHostRecord(otherHostID, "builder"))
	a.projects = []Project{{ID: "work", Name: "Work", HostID: remoteHostTestID, Path: "/srv/work"}}
	a.projectsLoaded = true
	now := time.Now()
	chats := []struct {
		title, projectID, hostID string
		age                      time.Duration
		want                     string
	}{
		{"Project chat", "work", remoteHostTestID, 8*time.Minute + 30*time.Second, "8m"},
		{"Other host chat", "work", otherHostID, 30*time.Minute + 30*time.Second, "builder · 30m"},
		{"Standalone chat", "", remoteHostTestID, 90 * time.Minute, "workspace · 1h"},
	}
	for _, tc := range chats {
		chat := newChatState(tc.title, tc.projectID)
		chat.meta.HostID = tc.hostID
		chat.meta.Updated = now.Add(-tc.age).UnixMilli()
		a.chats = append(a.chats, chat)
	}
	tt := ui.NewTester(a.View, 1100, 720)
	for _, width := range []float32{defaultSidebarWidth, minSidebarWidth} {
		a.sidebarWidth = width
		tt.Frame()
		for _, tc := range chats {
			row := requireSidebarRect(t, tt, "chat row "+tc.title)
			label, ok := tt.Find(tc.want)
			if !ok || label.Y < row.Y || label.Y+label.H > row.Y+row.H {
				t.Errorf("sidebar width %g: %q does not show %q in its row: %q", width, tc.title, tc.want, tt.Texts())
			}
		}
		if tt.HasText("workspace · 8m") {
			t.Errorf("sidebar width %g: the project chat repeats the host name", width)
		}
	}
}

func TestSidebarUnpairedRemoteProjectSaysSo(t *testing.T) {
	settingsFile(t)
	svc := mustOpenLocalDocs(t, t.TempDir())
	writeTestHost(t, svc, orphanHostTestID, "workspace")
	a := New("")
	a.localDocs = svc
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "workspace"))
	a.projects = []Project{
		{ID: "p2", Name: "Work", HostID: orphanHostTestID, Path: "/home/apple115/Work"},
		{ID: "p3", Name: "VPS", HostID: remoteHostTestID, Path: "/srv/vps"},
	}
	a.projectsLoaded = true
	tt := ui.NewTester(a.View, 1100, 720)
	switchSidebarProjectAnyWidth(t, tt, "p2")

	card, ok := tt.Find("sidebar bots section")
	if !ok {
		t.Fatalf("the BOTS section is missing: %q", tt.Texts())
	}
	dead, ok := tt.Find("bot card host workspace · 未配对")
	if !ok || dead.Y < card.Y || dead.Y+dead.H > card.Y+card.H {
		t.Fatalf("the unpaired Work card does not say 未配对: host=%+v card=%+v texts=%q",
			dead, card, tt.Texts())
	}
	if n := strings.Count(strings.Join(tt.Texts(), "\n"), "未配对"); n != 1 {
		t.Fatalf("未配对 appears %d times, want only on the unpaired card: %q", n, tt.Texts())
	}

	switchSidebarProjectAnyWidth(t, tt, "p3")
	card, ok = tt.Find("sidebar bots section")
	if !ok {
		t.Fatalf("the VPS BOTS section is missing: %q", tt.Texts())
	}
	live, ok := tt.Find("bot card host workspace")
	if !ok || live.Y < card.Y || live.Y+live.H > card.Y+card.H {
		t.Fatalf("the paired VPS card does not name the host plainly: host=%+v card=%+v texts=%q",
			live, card, tt.Texts())
	}
	if tt.HasText("未配对") {
		t.Fatalf("the paired project still reports 未配对: %q", tt.Texts())
	}
}
