package host

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

type fakeProjectTerminalsBackend struct {
	items map[string][]ProjectTerminalInfo
	text  map[string]string
	sent  []ProjectTerminalSendReq
}

func (f *fakeProjectTerminalsBackend) ListProjectTerminals(_ context.Context, project ProjectRef) ([]ProjectTerminalInfo, error) {
	return append([]ProjectTerminalInfo(nil), f.items[project.ProjectID]...), nil
}

func (f *fakeProjectTerminalsBackend) CreateProjectTerminal(_ context.Context, project ProjectRef, req CreateProjectTerminalReq) (ProjectTerminalInfo, error) {
	info := ProjectTerminalInfo{
		Address:   "t9",
		ProjectID: project.ProjectID,
		Name:      req.Name,
		PresetID:  req.PresetID,
		Status:    "running",
	}
	f.items[project.ProjectID] = append(f.items[project.ProjectID], info)
	return info, nil
}

func (f *fakeProjectTerminalsBackend) ReadProjectTerminal(_ context.Context, _ ProjectRef, address string, _ int) (ProjectTerminalReadResult, error) {
	return ProjectTerminalReadResult{Address: address, Text: f.text[address]}, nil
}

func (f *fakeProjectTerminalsBackend) SendProjectTerminal(_ context.Context, _ ProjectRef, req ProjectTerminalSendReq) error {
	f.sent = append(f.sent, req)
	return nil
}

func (f *fakeProjectTerminalsBackend) RenameProjectTerminal(_ context.Context, project ProjectRef, address, name string) error {
	for i := range f.items[project.ProjectID] {
		if f.items[project.ProjectID][i].Address == address {
			f.items[project.ProjectID][i].Name = name
		}
	}
	return nil
}

func (f *fakeProjectTerminalsBackend) CloseProjectTerminal(_ context.Context, project ProjectRef, address string) error {
	list := f.items[project.ProjectID]
	out := list[:0]
	for _, it := range list {
		if it.Address != address {
			out = append(out, it)
		}
	}
	f.items[project.ProjectID] = out
	return nil
}

type fakePTLink struct {
	calls []string
}

func (l *fakePTLink) Call(_ context.Context, method string, params, result any) error {
	l.calls = append(l.calls, method)
	if result == nil {
		return nil
	}
	var raw []byte
	switch method {
	case "terminal.project.list":
		raw, _ = json.Marshal(map[string]any{
			"terminals": []ProjectTerminalInfo{{Address: "t9", ProjectID: "proj-1", Name: "agy", Status: "running"}},
		})
	case "terminal.project.create":
		raw, _ = json.Marshal(ProjectTerminalInfo{Address: "t9", ProjectID: "proj-1", Name: "agy", PresetID: "p-agy", Status: "running"})
	case "terminal.project.read":
		raw, _ = json.Marshal(ProjectTerminalReadResult{Address: "t9", Text: "agy ready"})
	}
	if len(raw) > 0 {
		return json.Unmarshal(raw, result)
	}
	return nil
}

func TestProjectTerminalsLocalAndRemoteDowngrade(t *testing.T) {
	ctx := context.Background()
	ref := ProjectRef{ProjectID: "proj-1"}

	// LocalHost
	backend := &fakeProjectTerminalsBackend{
		items: map[string][]ProjectTerminalInfo{},
		text:  map[string]string{"t9": "agy ready"},
	}
	local := NewLocalHost("local", nil, nil, Caps{}).WithProjectTerminals(backend)
	if !local.ProjectTerminals().Supported() {
		t.Fatalf("local ProjectTerminals should be supported")
	}
	created, err := local.ProjectTerminals().Create(ctx, ref, CreateProjectTerminalReq{Name: "agy", Command: "agy", PresetID: "p-agy"})
	if err != nil || created.Address != "t9" {
		t.Fatalf("local Create = %+v, %v", created, err)
	}
	readRes, err := local.ProjectTerminals().Read(ctx, ref, "t9", 100)
	if err != nil || readRes.Text != "agy ready" {
		t.Fatalf("local Read = %+v, %v", readRes, err)
	}
	if err := local.ProjectTerminals().Send(ctx, ref, ProjectTerminalSendReq{Address: "t9", Text: "y"}); err != nil {
		t.Fatalf("local Send = %v", err)
	}
	if err := local.ProjectTerminals().Rename(ctx, ref, "t9", "agy-main"); err != nil {
		t.Fatalf("local Rename = %v", err)
	}
	list, err := local.ProjectTerminals().List(ctx, ref)
	if err != nil || len(list) != 1 || list[0].Name != "agy-main" {
		t.Fatalf("local List after rename = %+v, %v", list, err)
	}
	if err := local.ProjectTerminals().Close(ctx, ref, "t9"); err != nil {
		t.Fatalf("local Close = %v", err)
	}

	// RemoteHost v8 downgrade returns ErrOutdated without calling link
	oldLink := &fakePTLink{}
	oldRemote := NewRemoteHost("old", oldLink, Caps{Version: 8, Domains: DomainsAll})
	if oldRemote.ProjectTerminals().Supported() {
		t.Fatalf("v8 remote should not support ProjectTerminals")
	}
	if _, err := oldRemote.ProjectTerminals().List(ctx, ref); !errors.Is(err, ErrOutdated) {
		t.Fatalf("v8 List err = %v, want ErrOutdated", err)
	}
	if len(oldLink.calls) != 0 {
		t.Fatalf("v8 remote should not issue RPCs, got %v", oldLink.calls)
	}

	// RemoteHost v9 calls terminal.project.*
	v9Link := &fakePTLink{}
	v9Remote := NewRemoteHost("box", v9Link, Caps{Version: HostAPIVersion, Domains: DomainsAll})
	if !v9Remote.ProjectTerminals().Supported() {
		t.Fatalf("v9 remote should support ProjectTerminals")
	}
	if _, err := v9Remote.ProjectTerminals().Create(ctx, ref, CreateProjectTerminalReq{Name: "agy", Command: "agy", PresetID: "p-agy"}); err != nil {
		t.Fatalf("v9 Create err = %v", err)
	}
	if got, err := v9Remote.ProjectTerminals().Read(ctx, ref, "t9", 120); err != nil || got.Text != "agy ready" {
		t.Fatalf("v9 Read = %+v, %v", got, err)
	}
}
