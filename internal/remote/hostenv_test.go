package remote

import (
	"context"
	"encoding/json"
	"testing"

	"jijm/internal/model"
)

func TestServerHostEnvironmentsAndDirListEnv(t *testing.T) {
	backend := newHostGitBackend()
	backend.local.WithEnvironments(
		func(context.Context) ([]model.HostEnvironment, error) {
			return []model.HostEnvironment{
				{ID: "wsl:Ubuntu", Label: "WSL · Ubuntu", Kind: "wsl", Default: true, Home: "/home/dev", HCReady: true},
				{ID: "windows", Label: "Windows", Kind: "windows", Home: `C:\Users\dev`},
			}, nil
		},
		func(_ context.Context, env, path string) (model.DirListResult, error) {
			if env == "windows" {
				if path == "" {
					path = `C:\Users\dev`
				}
				return model.DirListResult{
					Path:    path,
					Entries: []model.DirEntry{{Name: "Projects", Dir: true}},
				}, nil
			}
			if path == "" {
				path = "/home/dev"
			}
			return model.DirListResult{
				Path:    path,
				Entries: []model.DirEntry{{Name: "code", Dir: true}},
			}, nil
		},
	)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "host.environments", map[string]any{})
	if !resp.OK {
		t.Fatalf("host.environments failed: %+v", resp.Error)
	}
	var envRes struct {
		Environments []model.HostEnvironment `json:"environments"`
	}
	if err := json.Unmarshal(resp.Result, &envRes); err != nil {
		t.Fatal(err)
	}
	if len(envRes.Environments) != 2 || envRes.Environments[0].ID != "wsl:Ubuntu" || !envRes.Environments[0].Default {
		t.Fatalf("environments = %+v", envRes.Environments)
	}

	wslResp := client.request(t, "dir.list", map[string]any{"env": "wsl:Ubuntu", "path": "/home/dev"})
	if !wslResp.OK {
		t.Fatalf("dir.list wsl failed: %+v", wslResp.Error)
	}
	var wslDir DirListResult
	if err := json.Unmarshal(wslResp.Result, &wslDir); err != nil {
		t.Fatal(err)
	}
	if wslDir.Path != "/home/dev" || len(wslDir.Entries) != 1 || wslDir.Entries[0].Name != "code" {
		t.Fatalf("wslDir = %+v", wslDir)
	}

	winResp := client.request(t, "dir.list", map[string]any{"env": "windows", "path": `C:\Users\dev`})
	if !winResp.OK {
		t.Fatalf("dir.list windows failed: %+v", winResp.Error)
	}
	var winDir DirListResult
	if err := json.Unmarshal(winResp.Result, &winDir); err != nil {
		t.Fatal(err)
	}
	if winDir.Path != `C:\Users\dev` || len(winDir.Entries) != 1 || winDir.Entries[0].Name != "Projects" {
		t.Fatalf("winDir = %+v", winDir)
	}

	// Clients that omit env still dispatch through DirListEnv so default_env / POSIX paths work.
	legacyResp := client.request(t, "dir.list", map[string]any{"path": "/home/dev"})
	if !legacyResp.OK {
		t.Fatalf("dir.list without env failed: %+v", legacyResp.Error)
	}
	var legacyDir DirListResult
	if err := json.Unmarshal(legacyResp.Result, &legacyDir); err != nil {
		t.Fatal(err)
	}
	if legacyDir.Path != "/home/dev" || len(legacyDir.Entries) != 1 || legacyDir.Entries[0].Name != "code" {
		t.Fatalf("legacyDir = %+v", legacyDir)
	}
}
