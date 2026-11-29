package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/remote"
)

func writeLocalEndpointForTest(t *testing.T, workspaceID string) remote.LocalEndpoint {
	t.Helper()
	ep := remote.LocalEndpoint{
		Version:     remote.LocalEndpointVersion,
		Socket:      "/tmp/jijm-local-test.sock",
		WorkspaceID: workspaceID,
		HostID:      "0123456789abcdef",
		HostKind:    "macos",
		PID:         os.Getpid(),
	}
	path := filepath.Join(t.TempDir(), "host.local.json")
	if err := remote.WriteLocalEndpoint(path, ep); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIJM_LOCAL_ENDPOINT", path)
	return ep
}

// TestGUIDocumentsJoinTheHostWorkspace is the replica's first run: the GUI
// opens its own directory, adopts the host's workspace id, and keeps its own
// device id for authorship.
func TestGUIDocumentsJoinTheHostWorkspace(t *testing.T) {
	ep := writeLocalEndpointForTest(t, "fedcba9876543210")
	guiDocs := filepath.Join(t.TempDir(), "gui-docs")
	t.Setenv("JIJM_GUI_DOCS", guiDocs)

	a := New("")
	a.guiClient = true
	if err := a.openLocalDocuments(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.localDocs.Close() })

	if got := a.localDocs.WorkspaceID(); got != ep.WorkspaceID {
		t.Fatalf("replica workspace = %q, want %q", got, ep.WorkspaceID)
	}
	if got := a.localDocs.DeviceID(); got == ep.HostID {
		t.Fatal("replica reused the host's device id")
	}
	if got := a.localDocs.Dir(); got != guiDocs {
		t.Fatalf("replica dir = %q, want %q", got, guiDocs)
	}
	project := Project{ID: "91dd6eaf", Name: "Project", Path: guiDocs}
	if err := a.localDocs.UpsertProject(project); err != nil {
		t.Fatal(err)
	}
	if got := a.localDocs.ProjectHostBinding(project.ID); got != ep.HostID {
		t.Fatalf("project belongs to %q, want host %q", got, ep.HostID)
	}
	if a.localHostEndpoint == nil || a.localHostEndpoint.HostID != ep.HostID {
		t.Fatalf("local endpoint = %+v", a.localHostEndpoint)
	}
}

// TestStartRemoteHostsAddsThisMachineAsALocalHost wires the endpoint into the
// same paired-host manager remote machines use, without a PSK or a network
// address.
func TestStartRemoteHostsAddsThisMachineAsALocalHost(t *testing.T) {
	ep := writeLocalEndpointForTest(t, "fedcba9876543210")
	t.Setenv("JIJM_GUI_DOCS", filepath.Join(t.TempDir(), "gui-docs"))
	t.Setenv("JIJM_HOSTS", filepath.Join(t.TempDir(), "hosts.json"))

	a := New("")
	a.guiClient = true
	if err := a.openLocalDocuments(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.localDocs.Close() })

	a.startRemoteHosts()
	t.Cleanup(a.stopRemoteHosts)
	t.Cleanup(a.stopRemoteChatLinks)

	if _, err := os.Stat(remoteHostsPath()); !os.IsNotExist(err) {
		t.Fatalf("GUI discovery must leave the shared peer registry alone: %v", err)
	}
	rec, ok := a.remoteHosts.registry.get(ep.HostID)
	if !ok {
		t.Fatal("local host record was not added")
	}
	if !rec.Local || rec.Socket != ep.Socket || rec.WorkspaceID != ep.WorkspaceID {
		t.Fatalf("local record = %+v", rec)
	}
	if rec.PSK != "" || rec.CertFingerprint != "" {
		t.Fatal("local record carries network pairing material")
	}
	states := a.remoteHosts.states()
	if len(states) != 1 || !states[0].Local || states[0].HostID != ep.HostID {
		t.Fatalf("states = %+v", states)
	}
}

func TestGUIKeepsLocalChatTargetWhenHostIsOffline(t *testing.T) {
	ep := writeLocalEndpointForTest(t, "fedcba9876543210")
	t.Setenv("JIJM_GUI_DOCS", filepath.Join(t.TempDir(), "gui-docs"))
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	a := New("")
	a.guiClient = true
	if err := a.openLocalDocuments(); err != nil {
		t.Fatal(err)
	}
	if err := a.localDocs.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(core.LocalEndpointPath()); err != nil {
		t.Fatal(err)
	}

	b := New("")
	b.guiClient = true
	if err := b.openLocalDocuments(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.localDocs.Close() })
	b.newChat()
	meta, ok := b.localDocs.ChatMeta(b.active().meta.ID)
	if !ok || meta.HostID != ep.HostID {
		t.Fatalf("offline chat binding = %q, found=%v, want %q", meta.HostID, ok, ep.HostID)
	}
}

func TestGUIDiscoversHostAfterOpeningReplica(t *testing.T) {
	endpointPath := filepath.Join(t.TempDir(), "host.local.json")
	t.Setenv("JIJM_LOCAL_ENDPOINT", endpointPath)
	t.Setenv("JIJM_GUI_DOCS", filepath.Join(t.TempDir(), "gui-docs"))
	t.Setenv("JIJM_HOSTS", filepath.Join(t.TempDir(), "hosts.json"))
	a := New("")
	a.guiClient = true
	a.runCtx = t.Context()
	dispatch := make(chan func(), 32)
	a.post = func(fn func()) { dispatch <- fn }
	if err := a.openLocalDocuments(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.localDocs.Close() })
	a.startRemoteHosts()
	t.Cleanup(a.stopRemoteHosts)
	t.Cleanup(a.stopRemoteChatLinks)

	ep := remote.LocalEndpoint{Socket: "/tmp/jijm-local-test.sock", WorkspaceID: "fedcba9876543210",
		HostID: "0123456789abcdef", HostKind: "macos", PID: os.Getpid()}
	if err := remote.WriteLocalEndpoint(endpointPath, ep); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for a.localExecutionHostID() != ep.HostID {
		select {
		case fn := <-dispatch:
			fn()
		case <-ctx.Done():
			t.Fatal("the open GUI did not discover the local host")
		}
	}
	if got := a.localDocs.WorkspaceID(); got != ep.WorkspaceID {
		t.Fatalf("workspace = %q, want %q", got, ep.WorkspaceID)
	}
}

func TestGUICreatesChatOnLocalHost(t *testing.T) {
	ep := writeLocalEndpointForTest(t, "fedcba9876543210")
	t.Setenv("JIJM_GUI_DOCS", filepath.Join(t.TempDir(), "gui-docs"))
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))

	a := New("")
	a.guiClient = true
	if err := a.openLocalDocuments(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.localDocs.Close() })

	a.newChat()
	chat := a.active()
	meta, ok := a.localDocs.ChatMeta(chat.meta.ID)
	if !ok || meta.HostID != ep.HostID || !a.chatIsRemote(chat) {
		t.Fatalf("new chat binding = %q, found=%v, want execution on %q", meta.HostID, ok, ep.HostID)
	}
}

func TestGUIEmptyWorkspaceDoesNotPersistStartupChatUntilItIsUsed(t *testing.T) {
	ep := writeLocalEndpointForTest(t, "fedcba9876543210")
	t.Setenv("JIJM_GUI_DOCS", filepath.Join(t.TempDir(), "gui-docs"))
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))

	a := New("")
	a.guiClient = true
	if err := a.openLocalDocuments(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.localDocs.Close() })
	chat := a.active()
	a.applyLoadedChats(nil, 1)
	if a.chatsSaving {
		t.Fatal("loading an empty replica started saving a placeholder chat")
	}

	a.draft = "hello"
	a.send(a.draft)
	meta, ok := a.localDocs.ChatMeta(chat.meta.ID)
	if !ok || meta.HostID != ep.HostID {
		t.Fatalf("first message binding = %q, found=%v, want %q", meta.HostID, ok, ep.HostID)
	}
}

// TestGUIDocsDirStaysApartFromTheHostDocs pins the process-lock boundary: the
// GUI replica and the host's authoritative directory can never be the same.
func TestGUIDocsDirStaysApartFromTheHostDocs(t *testing.T) {
	settings := filepath.Join(t.TempDir(), "settings.json")
	t.Setenv("JIJM_SETTINGS", settings)
	t.Setenv("JIJM_GUI_DOCS", "")
	if got, want := guiDocsDir(), filepath.Join(filepath.Dir(settings), "gui-docs"); got != want {
		t.Fatalf("gui docs dir = %q, want %q", got, want)
	}
	if guiDocsDir() == core.LocalDocsDir() {
		t.Fatal("GUI replica reuses the host docs directory")
	}
}
