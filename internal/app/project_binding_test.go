package app

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"jijm/internal/doc"
)

// TestLoadProjectsReadsTheHostBinding is the regression guard for the
// sidebar's Work row: the app reads the project list through
// localDocsService.DocGet, and the workspace host binding must survive that
// JSON round trip. A project bound to a paired host must reach the UI
// projection with its HostID, so the row names the host instead of "local".
func TestLoadProjectsReadsTheHostBinding(t *testing.T) {
	store := &fakeDocStore{version: 7, value: json.RawMessage(`{"projects":[
		{"id":"6af8fec1","name":"Work","path":"/home/u/Work","host_id":"` +
		remoteHostTestID + `","created":5}]}`)}

	projects, version, err := LoadProjects(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if version != 7 {
		t.Fatalf("version = %d, want 7", version)
	}
	if len(projects) != 1 {
		t.Fatalf("projects = %+v", projects)
	}
	p := projects[0]
	if p.HostID != remoteHostTestID {
		t.Fatalf("project HostID = %q, want %q", p.HostID, remoteHostTestID)
	}
	nameOf := func(id string) string {
		if id == remoteHostTestID {
			return "workspace"
		}
		return ""
	}
	if got := projectHostLabel(p, "bbbbbbbbbbbbbbbb", nameOf); got != "workspace" {
		t.Fatalf("projectHostLabel = %q, want the host name", got)
	}
}

// TestSaveProjectsKeepsHostBindingOutOfTheWrite covers the other half of the
// document contract: LoadProjects may carry host_id, but the write shape must
// not. A project list written to the legacy hc document must never gain a
// binding, even when the loaded rows carry one.
func TestSaveProjectsKeepsHostBindingOutOfTheWrite(t *testing.T) {
	store := &fakeDocStore{version: 1}
	projects := []Project{{
		ID: "6af8fec2", Name: "Work", HostID: remoteHostTestID, Path: "/home/u/Work",
	}}
	if _, err := SaveProjects(context.Background(), store, projects, 1, nil); err != nil {
		t.Fatal(err)
	}
	if len(store.sets) != 1 {
		t.Fatalf("sets = %+v", store.sets)
	}
	if bytes.Contains(store.value, []byte("host_id")) {
		t.Fatalf("the projects document gained a binding: %s", store.value)
	}
	body, ok := store.sets[0].value.(projectsDoc)
	if !ok || len(body.Projects) != 1 || body.Projects[0].HostID != remoteHostTestID {
		t.Fatalf("the in-process write lost the binding: %+v", store.sets[0].value)
	}
}

// TestLocalDocsProjectBindingSurvivesTheDocStoreSeam exercises the real
// production store: a project bound to a paired host is read with its
// binding, an ordinary edit writes no host_id op, and the binding the
// document holds is still reported afterwards.
func TestLocalDocsProjectBindingSurvivesTheDocStoreSeam(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const projectID = "6af8fec1"
	writeTestHost(t, svc, remoteHostTestID, "workspace")
	hlc := doc.HLC{MS: time.Now().Add(-time.Minute).UnixMilli()}
	op, err := doc.NewOp("workspace", "dddddddddddddddd", 1, hlc, "project.upsert", map[string]any{
		"id": projectID, "name": "Work", "path": "/home/u/Work",
		"host_id": remoteHostTestID, "created_at": int64(1762764000000),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportWorkspaceOps([]doc.Op{op}); err != nil {
		t.Fatalf("ImportWorkspaceOps: %v", err)
	}

	projects, version, err := LoadProjects(context.Background(), svc)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 || projects[0].HostID != remoteHostTestID {
		t.Fatalf("projects = %+v, want the remote binding", projects)
	}
	if got := projectHostLabel(projects[0], svc.DeviceID(), svc.HostName); got != "workspace" {
		t.Fatalf("projectHostLabel = %q, want workspace", got)
	}

	edited := projects[0]
	edited.Name = "Work renamed"
	edited.Machine = "studio"
	edited.Path = "/home/u/Work2"
	if _, err := SaveProjects(context.Background(), svc, []Project{edited}, version, projects); err != nil {
		t.Fatalf("SaveProjects: %v", err)
	}

	if row := projectRowHostID(t, svc, projectID); row != remoteHostTestID {
		t.Fatalf("project host_id after an edit = %q, want %q", row, remoteHostTestID)
	}
	written, ok := workspaceProjectOpFor(t, dir, projectID)
	if !ok || written.HostID != nil {
		t.Fatalf("the edit op wrote host_id: %+v", written)
	}
	again, _, err := LoadProjects(context.Background(), svc)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 1 || again[0].HostID != remoteHostTestID {
		t.Fatalf("the binding was lost by the edit: %+v", again)
	}
}
