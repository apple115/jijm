package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"jijm/internal/doc"
	"jijm/internal/hc"
)

// mustOpenLocalDocs opens a service on dir and closes it at test cleanup.
// A test that closes and reopens explicitly can call Close twice; the
// second close is a no-op.
func mustOpenLocalDocs(t *testing.T, dir string) *localDocsService {
	t.Helper()
	svc, err := openLocalDocs(dir)
	if err != nil {
		t.Fatalf("openLocalDocs(%q): %v", dir, err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

// flushLocalDocs makes queued document writes durable so a test may read the
// op logs from disk.
func flushLocalDocs(t *testing.T, svc *localDocsService) {
	t.Helper()
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
}

func localProjectsVersion(t *testing.T, svc *localDocsService) uint64 {
	t.Helper()
	_, version, err := svc.DocGet(context.Background(), ProjectsDoc)
	if err != nil {
		t.Fatalf("DocGet(%s): %v", ProjectsDoc, err)
	}
	return version
}

func localChatsVersion(t *testing.T, svc *localDocsService) uint64 {
	t.Helper()
	_, version, err := svc.DocGet(context.Background(), ChatsDoc)
	if err != nil {
		t.Fatalf("DocGet(%s): %v", ChatsDoc, err)
	}
	return version
}

func writeLocalProjects(t *testing.T, svc *localDocsService, projects []Project) uint64 {
	t.Helper()
	version, err := svc.DocSet(context.Background(), ProjectsDoc, projectsDoc{Projects: projects}, localProjectsVersion(t, svc))
	if err != nil {
		t.Fatalf("DocSet(%s): %v", ProjectsDoc, err)
	}
	return version
}

func writeLocalChats(t *testing.T, svc *localDocsService, chats []Chat) uint64 {
	t.Helper()
	version, err := svc.DocSet(context.Background(), ChatsDoc, chatsDoc{Chats: chats}, localChatsVersion(t, svc))
	if err != nil {
		t.Fatalf("DocSet(%s): %v", ChatsDoc, err)
	}
	return version
}

func readWorkspaceOpsFile(t *testing.T, dir string) []doc.Op {
	t.Helper()
	store, err := doc.OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	ops, err := store.ReadWorkspaceOps()
	if err != nil {
		t.Fatalf("ReadWorkspaceOps: %v", err)
	}
	return ops
}

func peerHostUpsert(t *testing.T, svc *localDocsService, hostID, name, kind string, ms int64) {
	t.Helper()
	const peer = "ffffffffffffffff"
	op, err := doc.NewOp("workspace", peer, svc.WorkspaceDoc().VV[peer]+1,
		doc.HLC{MS: time.Now().Add(2 * time.Minute).UnixMilli()}, "host.upsert", map[string]any{
			"id": hostID, "name": name, "kind": kind, "last_seen_ms": ms,
		})
	if err != nil {
		t.Fatalf("host.upsert op: %v", err)
	}
	if err := svc.ImportWorkspaceOps([]doc.Op{op}); err != nil {
		t.Fatalf("host.upsert import: %v", err)
	}
}

// projectRowHostID is one project's persisted host binding.
func projectRowHostID(t *testing.T, svc *localDocsService, id string) string {
	t.Helper()
	if ws := svc.WorkspaceDoc(); ws != nil {
		if project := ws.Projects[id]; project != nil {
			return project.HostID
		}
	}
	return ""
}

// workspaceProjectOpFor returns the last project.upsert op naming id.
func workspaceProjectOpFor(t *testing.T, dir, id string) (localProjectUpsert, bool) {
	t.Helper()
	var found localProjectUpsert
	ok := false
	for _, op := range readWorkspaceOpsFile(t, dir) {
		if op.Type != "project.upsert" {
			continue
		}
		var payload localProjectUpsert
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			t.Fatalf("decode project.upsert: %v", err)
		}
		if payload.ID == id {
			found, ok = payload, true
		}
	}
	return found, ok
}

// hostOpsNamed counts the host.upsert rows naming one hc machine.
func hostOpsNamed(t *testing.T, dir, name string) int {
	t.Helper()
	n := 0
	for _, op := range readWorkspaceOpsFile(t, dir) {
		if op.Type != "host.upsert" {
			continue
		}
		var payload localHostUpsert
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			t.Fatalf("decode host.upsert: %v", err)
		}
		if payload.Name == name {
			n++
		}
	}
	return n
}

// TestAppendWorkspaceOpRejectsInvalidOpBeforeAppend checks an invalid payload
// never reaches the op log: appendWorkspaceOpLocked must validate before it
// appends, while a legal op still appends and applies.
func TestAppendWorkspaceOpRejectsInvalidOpBeforeAppend(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	before := len(readWorkspaceOpsFile(t, dir))

	err := svc.AppendWorkspaceOp("project.upsert", localProjectUpsert{})
	if err == nil {
		t.Fatal("an empty project.upsert id was accepted")
	}
	if after := len(readWorkspaceOpsFile(t, dir)); after != before {
		t.Fatalf("invalid op reached the log: %d -> %d lines", before, after)
	}

	err = svc.AppendWorkspaceOp("project.upsert", localProjectUpsert{ID: "p1"})
	if err != nil {
		t.Fatalf("valid project.upsert: %v", err)
	}
	flushLocalDocs(t, svc)
	if after := len(readWorkspaceOpsFile(t, dir)); after != before+1 {
		t.Fatalf("valid op lines = %d, want %d", after, before+1)
	}
	project := svc.WorkspaceDoc().Projects["p1"]
	if project == nil {
		t.Fatal("valid project.upsert was not applied")
	}
}

func isLowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// TestLocalDocsWorkspaceRoundTrip is the task's failing test: projects and
// chats written through the DocStore seam survive a close and reopen, the
// device and workspace ids stay stable, and the hc document names are
// never used as local files.
func TestLocalDocsWorkspaceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)

	device := svc.DeviceID()
	workspace := svc.WorkspaceID()
	if !isLowerHex(device, 16) {
		t.Fatalf("device id %q is not 16 lowercase hex", device)
	}
	if !isLowerHex(workspace, 16) {
		t.Fatalf("workspace id %q is not 16 lowercase hex", workspace)
	}

	projects := []Project{
		{ID: "1a2b3c4d", Name: "jijm", Path: "/Users/apple115/Develop/jijm", Created: 1762764000},
		{ID: "5e6f7a8b", Name: "site", Machine: "vps", Path: "/srv/site", Created: 1762764001},
	}
	writeLocalProjects(t, svc, projects)

	chats := []Chat{
		{
			ID: "9f8e7d6c", Title: "refine workspace", ProjectID: "1a2b3c4d",
			SessionID: "session-1", Model: "opus", Effort: "high", Mode: "dontAsk",
			Created: 1762764002, Updated: 1762764002999,
		},
		{
			ID: "0a1b2c3d", Title: "site fix", ProjectID: "5e6f7a8b",
			Created: 1762764003, Updated: 1762764003000,
		},
	}
	writeLocalChats(t, svc, chats)

	// The projection carries the host binding: every project this app
	// creates belongs to this jijm host, so every chat inherits this device.
	// The hc machine name is a project field: it names where the path lives
	// and survives the reopen.
	wantChats := append([]Chat(nil), chats...)
	wantChats[0].HostID = device
	wantChats[1].HostID = device
	// The project projection carries the same binding: every project created
	// through this app belongs to this jijm host.
	wantProjects := append([]Project(nil), projects...)
	for i := range wantProjects {
		wantProjects[i].HostID = device
	}

	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened := mustOpenLocalDocs(t, dir)
	if got := reopened.DeviceID(); got != device {
		t.Fatalf("device id after reopen = %q, want %q", got, device)
	}
	if got := reopened.WorkspaceID(); got != workspace {
		t.Fatalf("workspace id after reopen = %q, want %q", got, workspace)
	}
	if got := reopened.ProjectList(); !reflect.DeepEqual(got, wantProjects) {
		t.Fatalf("projects after reopen = %+v, want %+v", got, wantProjects)
	}
	if got := reopened.ChatList(); !reflect.DeepEqual(got, wantChats) {
		t.Fatalf("chats after reopen = %+v, want %+v", got, wantChats)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == ProjectsDoc || entry.Name() == ChatsDoc {
			t.Fatalf("the local service wrote the hc document name %q", entry.Name())
		}
	}
}

// TestLocalDocsProjectBindsLocalJijmHost covers a project created against a
// named hc machine: the machine name is where the project's path lives, but
// the jijm host that owns the project (and every chat in it) is this device.
// A synthetic host derived from the name would never match a paired host's
// device id, so its chats could never start a sidecar or sync.
func TestLocalDocsProjectBindsLocalJijmHost(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const projectID = "1a2b3c4d"

	writeLocalProjects(t, svc, []Project{{
		ID: projectID, Name: "site", Machine: "studio", Path: "/srv/site", Created: 1762764000,
	}})

	if got := projectRowHostID(t, svc, projectID); got != svc.DeviceID() {
		t.Fatalf("project host_id = %q, want this device %q", got, svc.DeviceID())
	}
	op, ok := workspaceProjectOpFor(t, dir, projectID)
	if !ok || op.HostID == nil || *op.HostID != svc.DeviceID() {
		t.Fatalf("project.upsert = %+v, found %v; want host %q", op, ok, svc.DeviceID())
	}

	// No host row is minted for the machine; the machine lives on the
	// project row only.
	for id, host := range svc.WorkspaceDoc().Hosts {
		if host.Name == "studio" {
			t.Fatalf("a synthetic host %q was minted for the hc machine", id)
		}
	}
	if n := hostOpsNamed(t, dir, "studio"); n != 0 {
		t.Fatalf("host.upsert rows naming the machine = %d, want none", n)
	}

	// A chat in the project inherits the local host: the UI must not treat
	// it as remote, or it would wait for a host that can never own it.
	writeLocalChats(t, svc, []Chat{{
		ID: "9f8e7d6c", Title: "fix", ProjectID: projectID,
		Created: 1762764001, Updated: 1762764001000,
	}})
	chats := svc.ChatList()
	if len(chats) != 1 {
		t.Fatalf("chats = %+v", chats)
	}
	if chats[0].HostID != svc.DeviceID() || chats[0].Host != "" {
		t.Fatalf("chat binding = host_id %q host %q, want the local host",
			chats[0].HostID, chats[0].Host)
	}
	a := New("")
	a.localDocs = svc
	if a.chatIsRemote(&chatState{meta: chats[0]}) {
		t.Fatalf("a project chat was classified remote: %+v", chats[0])
	}
}

// TestLocalDocsProjectWithoutMachineBindsLocalHost is the regression guard:
// a local project keeps the local host binding.
func TestLocalDocsProjectWithoutMachineBindsLocalHost(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const projectID = "2b3c4d5e"

	writeLocalProjects(t, svc, []Project{{
		ID: projectID, Name: "local", Path: "/p", Created: 1762764000,
	}})

	if got := projectRowHostID(t, svc, projectID); got != svc.DeviceID() {
		t.Fatalf("project host_id = %q, want this device %q", got, svc.DeviceID())
	}
}

// TestLocalDocsProjectMachinePersists covers the hc machine as a project
// field: a project created for machine "studio" writes the machine and a
// fresh open still reports it, while the jijm host binding stays this device.
func TestLocalDocsProjectMachinePersists(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const projectID = "6f7a8b9c"
	device := svc.DeviceID()

	writeLocalProjects(t, svc, []Project{{
		ID: projectID, Name: "site", Machine: "studio", Path: "/srv/site", Created: 1762764000,
	}})

	op, ok := workspaceProjectOpFor(t, dir, projectID)
	if !ok || op.Machine == nil || *op.Machine != "studio" {
		t.Fatalf("project.upsert = %+v, found %v; want machine studio", op, ok)
	}
	if op.HostID == nil || *op.HostID != device {
		t.Fatalf("project.upsert host = %v, want this device %q", op.HostID, device)
	}
	if got := svc.ProjectList(); len(got) != 1 || got[0].Machine != "studio" {
		t.Fatalf("projects = %+v, want machine studio", got)
	}

	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened := mustOpenLocalDocs(t, dir)
	got := reopened.ProjectList()
	if len(got) != 1 || got[0].Machine != "studio" {
		t.Fatalf("projects after reopen = %+v, want machine studio", got)
	}
	if row := projectRowHostID(t, reopened, projectID); row != device {
		t.Fatalf("project host_id after reopen = %q, want this device %q", row, device)
	}
}

// TestLocalDocsProjectMachineUpdates covers the LWW machine field: a changed
// machine is written, an unrelated update leaves it untouched, and clearing
// to the local machine is an explicit write.
func TestLocalDocsProjectMachineUpdates(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	project := Project{ID: "7a8b9c0d", Name: "site", Machine: "studio", Path: "/srv/site", Created: 1762764000}
	writeLocalProjects(t, svc, []Project{project})

	moved := project
	moved.Machine = "gpu"
	writeLocalProjects(t, svc, []Project{moved})
	op, ok := workspaceProjectOpFor(t, dir, project.ID)
	if !ok || op.Machine == nil || *op.Machine != "gpu" {
		t.Fatalf("machine update op = %+v, found %v; want machine gpu", op, ok)
	}
	if got := svc.ProjectList(); len(got) != 1 || got[0].Machine != "gpu" {
		t.Fatalf("projects after machine change = %+v", got)
	}

	renamed := moved
	renamed.Name = "renamed"
	writeLocalProjects(t, svc, []Project{renamed})
	op, ok = workspaceProjectOpFor(t, dir, project.ID)
	if !ok || op.Machine != nil {
		t.Fatalf("rename op = %+v, want no machine field", op)
	}
	if got := svc.ProjectList(); len(got) != 1 || got[0].Machine != "gpu" {
		t.Fatalf("rename changed machine: %+v", got)
	}

	cleared := renamed
	cleared.Machine = ""
	writeLocalProjects(t, svc, []Project{cleared})
	op, ok = workspaceProjectOpFor(t, dir, project.ID)
	if !ok || op.Machine == nil || *op.Machine != "" {
		t.Fatalf("machine clear op = %+v, found %v; want an explicit empty machine", op, ok)
	}
	if got := svc.ProjectList(); len(got) != 1 || got[0].Machine != "" {
		t.Fatalf("projects after clearing machine = %+v", got)
	}
}

// TestLocalDocsUpdateKeepsProjectHostBinding covers the ordinary update
// path: an edit from this app, even one naming another Machine, must not
// rebind an existing project or rewrite its host_id field.
func TestLocalDocsUpdateKeepsProjectHostBinding(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const projectID = "3c4d5e6f"
	hlc := doc.HLC{MS: time.Now().Add(-time.Minute).UnixMilli()}

	// A user's project bound to a paired host arrives through sync.
	op, err := doc.NewOp("workspace", "aaaaaaaaaaaaaaaa", 1, hlc, "project.upsert", map[string]any{
		"id": projectID, "name": "old", "path": "/srv/old", "host_id": remoteHostTestID,
		"created_at": int64(1762764000000),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportWorkspaceOps([]doc.Op{op}); err != nil {
		t.Fatalf("ImportWorkspaceOps: %v", err)
	}

	writeLocalProjects(t, svc, []Project{{
		ID: projectID, Name: "new", Machine: "studio", Path: "/srv/old", Created: 1762764000,
	}})

	if got := projectRowHostID(t, svc, projectID); got != remoteHostTestID {
		t.Fatalf("project host_id after update = %q, want the stored %q", got, remoteHostTestID)
	}
	updated, ok := workspaceProjectOpFor(t, dir, projectID)
	if !ok || updated.Name == nil || *updated.Name != "new" {
		t.Fatalf("update op = %+v, found %v; want the new name", updated, ok)
	}
	if updated.HostID != nil {
		t.Fatalf("update rewrote host_id to %q", *updated.HostID)
	}
}

// TestLocalDocsMachineHostRowStaysInert covers a shipped workspace that
// already carries a synthetic machine row: the row is left untouched and no
// project binds to it.
func TestLocalDocsMachineHostRowStaysInert(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	// The old mapping's synthetic host id for machine "studio".
	const machineHostID = "688100d04ca8a6e7"
	writeTestHost(t, svc, machineHostID, "studio")
	const projectID = "4d5e6f70"

	writeLocalProjects(t, svc, []Project{{
		ID: projectID, Name: "site", Machine: "studio", Path: "/srv/site", Created: 1762764000,
	}})

	host := svc.WorkspaceDoc().Hosts[machineHostID]
	if host == nil || host.Name != "studio" {
		t.Fatalf("the pre-existing machine row was changed: %+v", host)
	}
	if got := projectRowHostID(t, svc, projectID); got != svc.DeviceID() {
		t.Fatalf("project host_id = %q, want this device %q", got, svc.DeviceID())
	}
	if n := hostOpsNamed(t, dir, "studio"); n != 1 {
		t.Fatalf("host.upsert rows naming the machine = %d, want the seeded one only", n)
	}
}

func TestLocalDocsFirstOpenCreatesDeviceAndHost(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)

	device := svc.DeviceID()
	workspace := svc.WorkspaceID()
	if !isLowerHex(device, 16) {
		t.Fatalf("device id %q is not 16 lowercase hex", device)
	}
	if !isLowerHex(workspace, 16) {
		t.Fatalf("workspace id %q is not 16 lowercase hex", workspace)
	}

	devicePath := filepath.Join(dir, "device")
	raw, err := os.ReadFile(devicePath)
	if err != nil {
		t.Fatalf("read device file: %v", err)
	}
	if string(raw) != device {
		t.Fatalf("device file = %q, want %q", raw, device)
	}
	info, err := os.Stat(devicePath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Fatalf("device file mode = %o, want 600", perm)
	}

	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	snapshot, err := os.ReadFile(filepath.Join(dir, "workspace.snapshot.json"))
	if err != nil {
		t.Fatalf("read workspace snapshot: %v", err)
	}
	var workspaceDoc doc.Workspace
	if err := json.Unmarshal(snapshot, &workspaceDoc); err != nil {
		t.Fatalf("decode workspace snapshot: %v", err)
	}
	if workspaceDoc.WorkspaceID != workspace {
		t.Fatalf("snapshot workspace id = %q, want %q", workspaceDoc.WorkspaceID, workspace)
	}
	if workspaceDoc.CreatedAt == 0 {
		t.Fatal("snapshot created_at is zero")
	}
	host := workspaceDoc.Hosts[device]
	if host == nil {
		t.Fatalf("local host %q missing from %+v", device, workspaceDoc.Hosts)
	}
	hostname, _ := os.Hostname()
	if host.Name != hostname {
		t.Fatalf("local host name = %q, want %q", host.Name, hostname)
	}
	if host.Kind != "macos" {
		t.Fatalf("local host kind = %q, want macos", host.Kind)
	}
}

// TestTouchLocalHostCoalescesAndRewritesOnIdentityChange covers the sync
// path's host refresh: no write inside the window, but a projected name or
// kind that no longer matches the live process identity lands immediately.
func TestTouchLocalHostCoalescesAndRewritesOnIdentityChange(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	hostID := svc.DeviceID()

	afterOpen := hostOpsNamed(t, dir, localHostname())
	if afterOpen == 0 {
		t.Fatal("opening the documents wrote no host.upsert row")
	}
	if err := svc.TouchLocalHost(); err != nil {
		t.Fatalf("TouchLocalHost inside the window: %v", err)
	}
	flushLocalDocs(t, svc)
	if got := hostOpsNamed(t, dir, localHostname()); got != afterOpen {
		t.Fatalf("host.upsert rows inside the window = %d, want %d", got, afterOpen)
	}

	// A row that lost the rename is corrected on the next touch instead of
	// waiting for the window to expire.
	peerHostUpsert(t, svc, hostID, "previous-name", localDocsHostKind(), time.Now().UnixMilli())
	if err := svc.TouchLocalHost(); err != nil {
		t.Fatalf("TouchLocalHost after a rename: %v", err)
	}
	flushLocalDocs(t, svc)
	if got := hostOpsNamed(t, dir, localHostname()); got != afterOpen+1 {
		t.Fatalf("host.upsert rows after a renamed row = %d, want %d", got, afterOpen+1)
	}
	name := svc.WorkspaceDoc().Hosts[hostID].Name
	if name != localHostname() {
		t.Fatalf("host name after the rewrite = %q, want %q", name, localHostname())
	}

	// The kind is part of the identity, so the same rule covers it.
	peerHostUpsert(t, svc, hostID, localHostname(), "other-kind", time.Now().UnixMilli())
	beforeKind := hostOpsNamed(t, dir, localHostname())
	if err := svc.TouchLocalHost(); err != nil {
		t.Fatalf("TouchLocalHost after a kind change: %v", err)
	}
	flushLocalDocs(t, svc)
	if got := hostOpsNamed(t, dir, localHostname()); got != beforeKind+1 {
		t.Fatalf("host.upsert rows after a changed kind = %d, want %d", got, beforeKind+1)
	}
	kind := svc.WorkspaceDoc().Hosts[hostID].Kind
	if kind != localDocsHostKind() {
		t.Fatalf("host kind after the rewrite = %q, want %q", kind, localDocsHostKind())
	}

	closed := mustOpenLocalDocs(t, t.TempDir())
	if err := closed.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := closed.TouchLocalHost(); !errors.Is(err, errLocalDocsClosed) {
		t.Fatalf("TouchLocalHost after Close = %v, want errLocalDocsClosed", err)
	}
}

func TestLocalDocsRenameWritesOnlyChangedFields(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)

	project := Project{ID: "1a2b3c4d", Name: "old", Path: "/p", Created: 1762764000}
	writeLocalProjects(t, svc, []Project{project})

	project.Name = "new"
	writeLocalProjects(t, svc, []Project{project})

	var rename doc.Op
	for _, op := range readWorkspaceOpsFile(t, dir) {
		if op.Type == "project.upsert" {
			rename = op
		}
	}
	if rename.Type != "project.upsert" {
		t.Fatal("no project.upsert op was written")
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(rename.Payload, &payload); err != nil {
		t.Fatalf("decode rename payload: %v", err)
	}
	if len(payload) != 2 {
		t.Fatalf("rename payload = %s, want only id and name", rename.Payload)
	}
	for _, key := range []string{"id", "name"} {
		if _, ok := payload[key]; !ok {
			t.Fatalf("rename payload = %s, missing %q", rename.Payload, key)
		}
	}
	for _, key := range []string{"path", "host_id", "created_at"} {
		if _, ok := payload[key]; ok {
			t.Fatalf("rename payload = %s, carries unchanged field %q", rename.Payload, key)
		}
	}

	got := svc.ProjectList()
	if len(got) != 1 || got[0].Name != "new" {
		t.Fatalf("projects after rename = %+v", got)
	}
}

func TestLocalDocsDeleteWritesTombstone(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)

	keep := Project{ID: "1a2b3c4d", Name: "keep", Path: "/k", Created: 1762764000}
	gone := Project{ID: "5e6f7a8b", Name: "gone", Path: "/g", Created: 1762764001}
	writeLocalProjects(t, svc, []Project{keep, gone})
	writeLocalProjects(t, svc, []Project{keep})

	found := false
	for _, op := range readWorkspaceOpsFile(t, dir) {
		if op.Type != "project.delete" {
			continue
		}
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			t.Fatalf("decode project.delete payload: %v", err)
		}
		if payload.ID == gone.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("no project.delete tombstone for %q", gone.ID)
	}
	if got := svc.ProjectList(); len(got) != 1 || got[0].ID != keep.ID {
		t.Fatalf("projects after delete = %+v", got)
	}

	// A later list that names the deleted id again must not resurrect it.
	writeLocalProjects(t, svc, []Project{keep, gone})
	if got := svc.ProjectList(); len(got) != 1 || got[0].ID != keep.ID {
		t.Fatalf("projects after resurrect attempt = %+v", got)
	}

	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened := mustOpenLocalDocs(t, dir)
	if got := reopened.ProjectList(); len(got) != 1 || got[0].ID != keep.ID {
		t.Fatalf("projects after reopen = %+v", got)
	}
}

// TestLocalDocsDeleteChatRemovesDocument covers the local half of deletion:
// once the workspace tombstone is written, the chat's document must not stay
// on disk as readable history.
func TestLocalDocsDeleteChatRemovesDocument(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const chatID = "c1c1c1c1"
	writeLocalChats(t, svc, []Chat{{
		ID: chatID, Title: "delete me", Created: 1762764000, Updated: 1762764000000,
	}})
	if _, err := svc.AppendChatItem(chatID, ChatItem{
		ID: "msg:1", Kind: ChatUser, Text: "hello", Time: time.UnixMilli(1762764000000),
	}); err != nil {
		t.Fatalf("AppendChatItem: %v", err)
	}
	if err := svc.SaveChatDoc(chatID); err != nil {
		t.Fatalf("SaveChatDoc: %v", err)
	}
	snapshot := filepath.Join(dir, "chat-"+chatID+".snapshot.json")
	ops := filepath.Join(dir, "chat-"+chatID+".ops.jsonl")
	for _, path := range []string{snapshot, ops} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("chat document %s is missing before deletion: %v", path, err)
		}
	}

	writeLocalChats(t, svc, nil)
	for _, path := range []string{snapshot, ops} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("chat document %s survived deletion: %v", path, err)
		}
	}
	if items, err := svc.LoadChatItems(chatID); err != nil || len(items) != 0 {
		t.Fatalf("LoadChatItems after deletion = %+v, %v; want empty", items, err)
	}
}

func TestLocalDocsVersionConflict(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)

	version := localProjectsVersion(t, svc)
	project := Project{ID: "1a2b3c4d", Name: "one", Path: "/p", Created: 1762764000}
	next, err := svc.DocSet(context.Background(), ProjectsDoc, projectsDoc{Projects: []Project{project}}, version)
	if err != nil {
		t.Fatalf("first DocSet: %v", err)
	}
	if next == version {
		t.Fatalf("version did not advance from %d", version)
	}

	if _, err := svc.DocSet(context.Background(), ProjectsDoc, projectsDoc{}, version); err == nil {
		t.Fatal("a stale write was accepted")
	} else if !isVersionConflict(err) {
		t.Fatalf("stale write error %v is not a version conflict", err)
	}
	if got := svc.ProjectList(); len(got) != 1 || got[0].ID != project.ID {
		t.Fatalf("stale write changed the list: %+v", got)
	}

	if _, err := svc.DocSet(context.Background(), ProjectsDoc, projectsDoc{}, next); err != nil {
		t.Fatalf("write with the current version: %v", err)
	}
	if got := svc.ProjectList(); len(got) != 0 {
		t.Fatalf("projects after delete = %+v", got)
	}
}

func TestLocalDocsClockRollback(t *testing.T) {
	dir := t.TempDir()

	// Seed a workspace and a chat document whose stamps are in the future,
	// as a wall-clock rollback would leave them.
	store, err := doc.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	workspace := doc.NewWorkspace("0123456789abcdef", 1700000000000)
	futureWorkspace := doc.HLC{MS: time.Now().Add(time.Hour).UnixMilli(), Counter: 7}
	op, err := doc.NewOp("workspace", "aaaaaaaaaaaaaaaa", 1, futureWorkspace,
		"host.upsert", map[string]any{"id": "aaaaaaaaaaaaaaaa", "name": "old", "kind": "macos"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendWorkspaceOp(op); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveWorkspace(workspace); err != nil {
		t.Fatal(err)
	}

	chat := doc.NewChatDoc("abcdef01")
	futureChat := doc.HLC{MS: futureWorkspace.MS + 1000, Counter: 0}
	chatOp, err := doc.NewOp("chat-abcdef01", "aaaaaaaaaaaaaaaa", 1, futureChat,
		"item.add", map[string]any{"id": "item-1", "kind": "user"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendChatOp("abcdef01", chatOp); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveChat(chat); err != nil {
		t.Fatal(err)
	}

	svc := mustOpenLocalDocs(t, dir)
	writeLocalProjects(t, svc, []Project{
		{ID: "1a2b3c4d", Name: "after rollback", Path: "/p", Created: 1762764000},
	})

	var latest doc.Op
	for _, op := range readWorkspaceOpsFile(t, dir) {
		if op.Type == "project.upsert" {
			latest = op
		}
	}
	if latest.Type != "project.upsert" {
		t.Fatal("no project.upsert op was written")
	}
	if latest.HLC.Compare(futureWorkspace) <= 0 {
		t.Fatalf("project op HLC %+v did not advance past the loaded workspace HLC %+v", latest.HLC, futureWorkspace)
	}

	// Chat documents now load lazily, so the workspace op above never saw the
	// chat's stamp. The invariant is per document: writing into the chat
	// loads it first and stamps the op above the chat's own HLCs.
	if err := svc.SetChatItemText("abcdef01", "item-1", "after rollback"); err != nil {
		t.Fatalf("SetChatItemText: %v", err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	var chatLatest doc.Op
	for _, op := range readChatOpsFile(t, dir, "abcdef01") {
		if op.Device == svc.DeviceID() {
			chatLatest = op
		}
	}
	if chatLatest.Type == "" {
		t.Fatal("no local chat op was written")
	}
	if chatLatest.HLC.Compare(futureChat) <= 0 {
		t.Fatalf("chat op HLC %+v did not advance past the loaded chat HLC %+v", chatLatest.HLC, futureChat)
	}
}

func TestLocalDocsImportsOps(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	legacy := "aaaaaaaaaaaaaaaa"
	hlc := doc.HLC{MS: time.Now().Add(-time.Minute).UnixMilli()}

	hostOp, err := doc.NewOp("workspace", legacy, 1, hlc, "host.upsert",
		map[string]any{"id": legacy, "name": "old-mac", "kind": "macos"})
	if err != nil {
		t.Fatal(err)
	}
	projectOp, err := doc.NewOp("workspace", legacy, 2, hlc, "project.upsert", map[string]any{
		"id": "1a2b3c4d", "name": "legacy", "machine": "old-mac", "path": "/legacy", "host_id": legacy,
		"created_at": int64(1762764000000),
	})
	if err != nil {
		t.Fatal(err)
	}
	chatOp, err := doc.NewOp("workspace", legacy, 3, hlc, "chat.upsert", map[string]any{
		"id": "9f8e7d6c", "title": "legacy chat", "project_id": "1a2b3c4d",
		"host_id": legacy, "created_at": int64(1762764001000), "updated_at": int64(1762764001999),
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionOp, err := doc.NewOp("workspace", legacy, 4, hlc, "chat.session",
		map[string]any{"id": "9f8e7d6c", "session_id": "sess-legacy"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportWorkspaceOps([]doc.Op{hostOp, projectOp, chatOp, sessionOp}); err != nil {
		t.Fatalf("ImportWorkspaceOps: %v", err)
	}

	projects := svc.ProjectList()
	if len(projects) != 1 || projects[0].Name != "legacy" || projects[0].Machine != "old-mac" {
		t.Fatalf("imported projects = %+v", projects)
	}
	chats := svc.ChatList()
	if len(chats) != 1 || chats[0].Title != "legacy chat" || chats[0].SessionID != "sess-legacy" {
		t.Fatalf("imported chats = %+v", chats)
	}

	itemOp, err := doc.NewOp("chat-9f8e7d6c", legacy, 1, hlc, "item.add",
		map[string]any{"id": "item-1", "kind": "user", "author": legacy, "created_ms": int64(1762764001000)})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportChatOps("9f8e7d6c", []doc.Op{itemOp}); err != nil {
		t.Fatalf("ImportChatOps: %v", err)
	}

	// A local write after the import keeps its own device id and sequence
	// space, and its HLC follows the imported stamps.
	renamed := projects[0]
	renamed.Name = "legacy renamed"
	writeLocalProjects(t, svc, []Project{renamed})
	var latest doc.Op
	for _, op := range readWorkspaceOpsFile(t, dir) {
		if op.Type == "project.upsert" && op.Device == svc.DeviceID() {
			latest = op
		}
	}
	if latest.Device != svc.DeviceID() || latest.Seq == 0 {
		t.Fatalf("local op envelope = %+v", latest)
	}
	if latest.HLC.Compare(hlc) <= 0 {
		t.Fatalf("local op HLC %+v did not advance past imported HLC %+v", latest.HLC, hlc)
	}
}

// TestLocalDocsPartialImportMovesCAS covers a migration that applies some
// workspace ops and then fails: a list write captured before the import must
// not succeed and tombstone the rows the import already applied.
func TestLocalDocsPartialImportMovesCAS(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	version := localProjectsVersion(t, svc)
	legacy := "aaaaaaaaaaaaaaaa"
	hlc := doc.HLC{MS: time.Now().Add(-time.Minute).UnixMilli()}

	projectOp, err := doc.NewOp("workspace", legacy, 1, hlc, "project.upsert", map[string]any{
		"id": "1a2b3c4d", "name": "imported", "path": "/imported", "host_id": legacy,
		"created_at": int64(1762764000000),
	})
	if err != nil {
		t.Fatal(err)
	}
	badOp, err := doc.NewOp("workspace", legacy, 2, hlc, "bogus", map[string]any{"id": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportWorkspaceOps([]doc.Op{projectOp, badOp}); err == nil {
		t.Fatal("ImportWorkspaceOps accepted an unsupported op")
	}

	if _, err := svc.DocSet(context.Background(), ProjectsDoc, projectsDoc{}, version); !isVersionConflict(err) {
		t.Fatalf("DocSet after a partial import = %v, want a version conflict", err)
	}
	if got := svc.ProjectList(); len(got) != 1 || got[0].ID != "1a2b3c4d" {
		t.Fatalf("the stale list write changed the imported projects: %+v", got)
	}
}

func TestLocalDocsUnknownDocumentIsNotFound(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)

	if _, _, err := svc.DocGet(context.Background(), "jijm.unknown"); !isNotFound(err) {
		t.Fatalf("DocGet of an unknown document = %v, want not_found", err)
	}
}

func TestLocalDocsDocStoreSeam(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)

	a := New("")
	if a.docStore() != nil {
		t.Fatal("docStore is not nil before local docs open and without hc")
	}
	a.localDocs = svc
	if a.docStore() != svc {
		t.Fatal("docStore does not return the local service")
	}
	override := newMemDocStore()
	a.docsOverride = override
	if a.docStore() != override {
		t.Fatal("docStore ignored docsOverride")
	}
}

// TestLocalDocsRefusesSecondInstance covers two jijm processes sharing one
// docs directory: both would mint the same device id and sequence numbers, so
// the second must not open the same logs.
func TestLocalDocsRefusesSecondInstance(t *testing.T) {
	dir := t.TempDir()
	first := mustOpenLocalDocs(t, dir)

	if _, err := openLocalDocs(dir); err == nil {
		t.Fatal("a second service opened a docs directory already in use")
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	second := mustOpenLocalDocs(t, dir)
	if second == nil {
		t.Fatal("the docs directory did not reopen after the first instance closed")
	}
}

// TestLocalDocsSkipsUnreadableChatDoc covers one corrupt chat op log: the
// workspace and the other chats must still open, and the damaged chat must
// keep reporting an error instead of being replaced by an empty document.
func TestLocalDocsSkipsUnreadableChatDoc(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	if _, err := svc.AppendChatItem("aaaaaaaa", ChatItem{Kind: ChatUser, Text: "kept"}); err != nil {
		t.Fatalf("AppendChatItem: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "chat-bbbbbbbb.ops.jsonl"), []byte("{broken\n"), 0600); err != nil {
		t.Fatal(err)
	}

	reopened, err := openLocalDocs(dir)
	if err != nil {
		t.Fatalf("one unreadable chat document blocked the local layer: %v", err)
	}
	defer reopened.Close()
	if reopened.LoadWarning() != nil {
		t.Fatalf("open reported a load warning before the startup scan: %v", reopened.LoadWarning())
	}
	if _, err := reopened.StartupChatExecScan(); err != nil {
		t.Fatalf("StartupChatExecScan: %v", err)
	}
	if reopened.LoadWarning() == nil {
		t.Fatal("the unreadable chat document was not reported")
	}
	items, err := reopened.LoadChatItems("aaaaaaaa")
	if err != nil {
		t.Fatalf("the healthy chat did not load: %v", err)
	}
	if len(items) != 1 || items[0].Text != "kept" {
		t.Fatalf("healthy chat items = %+v", items)
	}
	if _, err := reopened.LoadChatItems("bbbbbbbb"); err == nil {
		t.Fatal("the unreadable chat loaded as an empty document")
	}
}

// TestLocalDocsOpenFailureKeepsHCReadOnly covers a workspace that cannot be
// read even after the store's .bak/ops fallback: the app must warn that
// history will not be saved and must not fall back to writing hc documents,
// where the next local start would never read it.
func TestLocalDocsOpenFailureKeepsHCReadOnly(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "workspace.snapshot.json"), []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "workspace.ops.jsonl"), []byte("{broken\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIJM_DOCS", dir)
	a := New("")
	a.hc = hc.New(hc.Options{})
	a.openLocalDocuments()

	if a.localDocs != nil {
		t.Fatal("openLocalDocuments opened a workspace that cannot be read")
	}
	if a.docStore() != nil {
		t.Fatal("a failed local layer fell back to writing hc documents")
	}
	found := false
	for _, n := range a.notices {
		if strings.Contains(n.text, "不会保存聊天记录") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no warning that history will not be saved: %+v", a.notices)
	}
}

// TestLocalDocsChatAutoTitleRoundTrip checks the eligibility flag through
// the workspace layer: a new row writes it, the projection and ChatTitle
// read it, an existing-row diff writes a later change, and a reopen keeps it.
func TestLocalDocsChatAutoTitleRoundTrip(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)

	eligible := Chat{
		ID: "9f8e7d6c", Title: "chat 1", AutoTitle: true,
		Created: 1762764002, Updated: 1762764002999,
	}
	legacy := Chat{
		ID: "0a1b2c3d", Title: "legacy", Created: 1762764003, Updated: 1762764003000,
	}
	if err := svc.CreateChatRow(eligible); err != nil {
		t.Fatalf("CreateChatRow(eligible): %v", err)
	}
	if err := svc.CreateChatRow(legacy); err != nil {
		t.Fatalf("CreateChatRow(legacy): %v", err)
	}
	byID := func(chats []Chat) map[string]Chat {
		out := make(map[string]Chat, len(chats))
		for _, c := range chats {
			out[c.ID] = c
		}
		return out
	}
	projection := byID(svc.ChatList())
	if !projection[eligible.ID].AutoTitle {
		t.Fatalf("new row projection %+v", projection[eligible.ID])
	}
	if projection[legacy.ID].AutoTitle {
		t.Fatalf("legacy row projection %+v", projection[legacy.ID])
	}
	if title, ok := svc.ChatTitle(eligible.ID); !ok || title != "chat 1" {
		t.Fatalf("ChatTitle = %q, %v", title, ok)
	}
	if _, ok := svc.ChatTitle("ffffffff"); ok {
		t.Fatal("ChatTitle reported a chat this document does not hold")
	}

	if err := svc.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	created := false
	for _, op := range readWorkspaceOpsFile(t, dir) {
		if op.Type != "chat.upsert" {
			continue
		}
		var payload localChatUpsert
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			t.Fatalf("decode chat.upsert: %v", err)
		}
		if payload.ID == eligible.ID && payload.AutoTitle != nil && *payload.AutoTitle {
			created = true
		}
	}
	if !created {
		t.Fatal("the new chat row did not carry auto_title")
	}

	// A legacy row that becomes eligible later is an ordinary field diff.
	legacy.AutoTitle = true
	version := localChatsVersion(t, svc)
	if _, err := svc.DocSet(context.Background(), ChatsDoc, chatsDoc{Chats: []Chat{eligible, legacy}}, version); err != nil {
		t.Fatalf("DocSet(%s): %v", ChatsDoc, err)
	}
	if !byID(svc.ChatList())[legacy.ID].AutoTitle {
		t.Fatal("the diff write did not apply auto_title")
	}

	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened := mustOpenLocalDocs(t, dir)
	after := byID(reopened.ChatList())
	if !after[eligible.ID].AutoTitle || !after[legacy.ID].AutoTitle {
		t.Fatalf("chats after reopen %+v", after)
	}
}
