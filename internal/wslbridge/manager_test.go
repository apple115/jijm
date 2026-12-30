package wslbridge

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"

	"jijm/internal/model"
)

func TestResolveDefaultEnvAndParseWSLList(t *testing.T) {
	// UTF-16LE with BOM, as output by wsl.exe --list --quiet on Windows.
	text := "\ufeffUbuntu-24.04\r\nDebian\r\n"
	u16 := utf16.Encode([]rune(text))
	raw := make([]byte, len(u16)*2)
	for i, v := range u16 {
		raw[i*2] = byte(v)
		raw[i*2+1] = byte(v >> 8)
	}
	distros := ParseWSLListOutput(raw)
	if len(distros) != 2 || distros[0].Name != "Ubuntu-24.04" || !distros[0].Default || distros[1].Name != "Debian" {
		t.Fatalf("ParseWSLListOutput = %+v", distros)
	}
	if got := ResolveDefaultEnv("", distros); got != "wsl:Ubuntu-24.04" {
		t.Fatalf("ResolveDefaultEnv(default) = %q", got)
	}
	if got := ResolveDefaultEnv("windows", distros); got != "windows" {
		t.Fatalf("ResolveDefaultEnv(override) = %q", got)
	}
	if got := ResolveDefaultEnv("", nil); got != "windows" {
		t.Fatalf("ResolveDefaultEnv(no wsl) = %q", got)
	}
}

func TestManagerEnvironmentsDirListAndStageFile(t *testing.T) {
	mgr := NewManager(ManagerConfig{
		ListDistros: func(context.Context) []DistroInfo {
			return []DistroInfo{{Name: "Ubuntu", Default: true}}
		},
		Dial: func(_ context.Context, distro string) (*Client, error) {
			c, s := net.Pipe()
			NewServer(s, ServerHandlers{
				Probe: func(context.Context) (ProbeResult, error) {
					return ProbeResult{Home: "/home/dev", HCPath: "/usr/bin/hc", InotifyOK: true}, nil
				},
				DirList: func(_ context.Context, path string) (model.DirListResult, error) {
					if path == "" {
						path = "/home/dev"
					}
					return model.DirListResult{
						Path:    path,
						Entries: []model.DirEntry{{Name: "repo", Dir: true}},
					}, nil
				},
				StageBlob: func(_ context.Context, req BlobStageReq) (BlobStageResult, error) {
					return BlobStageResult{Path: "/home/dev/.cache/jijm/blobs/" + req.SHA256 + req.Ext}, nil
				},
			})
			return NewClient(c), nil
		},
	})
	defer mgr.Close()

	ctx := context.Background()
	if _, err := mgr.ProbeDistro(ctx, "Ubuntu"); err != nil {
		t.Fatalf("ProbeDistro: %v", err)
	}
	envs, err := mgr.Environments(ctx)
	if err != nil {
		t.Fatalf("Environments: %v", err)
	}
	if len(envs) != 2 || envs[0].ID != "wsl:Ubuntu" || !envs[0].Default || !envs[0].HCReady || envs[1].ID != "windows" {
		t.Fatalf("envs = %+v", envs)
	}

	dl, err := mgr.DirListEnv(ctx, "", "")
	if err != nil || dl.Path != "/home/dev" || len(dl.Entries) != 1 {
		t.Fatalf("DirListEnv(default wsl) = %+v, err=%v", dl, err)
	}

	tmpDir := t.TempDir()
	winFile := filepath.Join(tmpDir, "shot.png")
	if err := os.WriteFile(winFile, []byte("PNGDATA"), 0o600); err != nil {
		t.Fatal(err)
	}
	winDL, err := mgr.DirListEnv(ctx, "windows", tmpDir)
	if err != nil || len(winDL.Entries) != 1 || winDL.Entries[0].Name != "shot.png" {
		t.Fatalf("DirListEnv(windows) = %+v, err=%v", winDL, err)
	}

	staged, err := mgr.StageHostFile(ctx, "Ubuntu", winFile)
	if err != nil || filepath.Ext(staged) != ".png" {
		t.Fatalf("StageHostFile = %q, err=%v", staged, err)
	}
}
