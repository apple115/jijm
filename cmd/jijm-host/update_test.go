package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const updateTestAssetName = "jijm-host-linux-amd64"

type updateCommands struct {
	calls  []string
	active bool
}

func (c *updateCommands) run(name string, args ...string) (string, error) {
	c.calls = append(c.calls, strings.Join(append([]string{name}, args...), " "))
	if name != "systemctl" {
		return "jijm-host.service: Job failed, see journal", nil
	}
	if len(args) >= 2 && args[0] == "is-active" {
		if c.active {
			return "active", nil
		}
		return "activating", errors.New("exit status 3")
	}
	return "", nil
}

type updateFixture struct {
	env      *updateEnv
	commands *updateCommands
	stdout   bytes.Buffer
	stderr   bytes.Buffer
	bin      string
	sha256   string
	size     int64
	server   *httptest.Server
}

func newUpdateFixture(t *testing.T, installed, published []byte) *updateFixture {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "jijm-host")
	if err := os.WriteFile(bin, installed, 0o755); err != nil {
		t.Fatalf("writing the installed binary: %v", err)
	}
	sum := sha256.Sum256(published)
	f := &updateFixture{
		commands: &updateCommands{active: true},
		bin:      bin,
		sha256:   hex.EncodeToString(sum[:]),
		size:     int64(len(published)),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/jijm-host-manifest.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(hostManifest{
			App:     "jijm-host",
			Version: "0.2.0",
			Architectures: map[string]hostAsset{
				"amd64": {
					Name:   updateTestAssetName,
					SHA256: f.sha256,
					Size:   f.size,
					URL:    f.server.URL + "/" + updateTestAssetName,
				},
			},
		})
	})
	mux.HandleFunc("/"+updateTestAssetName, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(published)
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	f.env = &updateEnv{
		httpClient: f.server.Client(),
		run:        f.commands.run,
		sleep:      func(time.Duration) {},
		now:        func() time.Time { return time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC) },
		getuid:     func() int { return 0 },
		out:        &f.stdout,
		err:        &f.stderr,
		base:       f.server.URL,
		bin:        bin,
		service:    "jijm-host",
		arch:       "amd64",
	}
	return f
}

func TestUpdateCheckComparesTheInstalledDigest(t *testing.T) {
	t.Run("up to date", func(t *testing.T) {
		binary := []byte("same release")
		f := newUpdateFixture(t, binary, binary)
		if code := runUpdate(f.env, true); code != 0 {
			t.Fatalf("--check exited %d: %s", code, f.stderr.String())
		}
		if got := f.stdout.String(); !strings.Contains(got, "up to date") {
			t.Fatalf("stdout = %q", got)
		}
		if len(f.commands.calls) != 0 {
			t.Fatalf("--check ran %q", f.commands.calls)
		}
	})

	t.Run("update available", func(t *testing.T) {
		f := newUpdateFixture(t, []byte("installed"), []byte("published"))
		if code := runUpdate(f.env, true); code != 1 {
			t.Fatalf("--check exited %d: %s", code, f.stderr.String())
		}
		got := f.stdout.String()
		if !strings.Contains(got, "update available") || !strings.Contains(got, "0.2.0") {
			t.Fatalf("stdout = %q", got)
		}
		if len(f.commands.calls) != 0 {
			t.Fatalf("--check ran %q", f.commands.calls)
		}
	})
}

func TestUpdateInstallsThePublishedBinary(t *testing.T) {
	installed, published := []byte("installed"), []byte("published")
	f := newUpdateFixture(t, installed, published)

	if code := runUpdate(f.env, false); code != 0 {
		t.Fatalf("update exited %d: %s", code, f.stderr.String())
	}
	got, err := os.ReadFile(f.bin)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, published) {
		t.Fatalf("the binary = %q, want the published %q", got, published)
	}
	info, err := os.Stat(f.bin)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %v, want 0755", info.Mode().Perm())
	}
	backups, err := filepath.Glob(f.bin + ".pre-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 1 {
		t.Fatalf("backups = %q, want one", backups)
	}
	kept, err := os.ReadFile(backups[0])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(kept, installed) {
		t.Fatalf("the backup = %q, want the installed %q", kept, installed)
	}
	want := []string{
		"systemctl stop jijm-host",
		"systemctl start jijm-host",
		"systemctl is-active jijm-host",
	}
	if !slices.Equal(f.commands.calls, want) {
		t.Fatalf("calls = %q, want %q", f.commands.calls, want)
	}
	if got := f.stdout.String(); !strings.Contains(got, "updated") {
		t.Fatalf("stdout = %q", got)
	}
}

func TestUpdateRejectsCorruptDownloadsBeforeStopping(t *testing.T) {
	installed, published := []byte("installed"), []byte("published")
	t.Run("checksum", func(t *testing.T) {
		f := newUpdateFixture(t, installed, published)
		f.sha256 = strings.Repeat("0", 64)
		if code := runUpdate(f.env, false); code != 1 {
			t.Fatalf("exit = %d", code)
		}
		if got := f.stderr.String(); !strings.Contains(got, "checksum mismatch") {
			t.Fatalf("stderr = %q", got)
		}
		assertUpdateUntouched(t, f, installed)
	})
	t.Run("size", func(t *testing.T) {
		f := newUpdateFixture(t, installed, published)
		f.size = int64(len(published)) + 1
		if code := runUpdate(f.env, false); code != 1 {
			t.Fatalf("exit = %d", code)
		}
		if got := f.stderr.String(); !strings.Contains(got, "size") {
			t.Fatalf("stderr = %q", got)
		}
		assertUpdateUntouched(t, f, installed)
	})
}

func assertUpdateUntouched(t *testing.T, f *updateFixture, installed []byte) {
	t.Helper()
	if len(f.commands.calls) != 0 {
		t.Fatalf("a corrupt download ran %q", f.commands.calls)
	}
	got, err := os.ReadFile(f.bin)
	if err != nil || !bytes.Equal(got, installed) {
		t.Fatalf("the binary changed: %q, %v", got, err)
	}
	backups, err := filepath.Glob(f.bin + ".pre-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 0 {
		t.Fatalf("a corrupt download kept backups %q", backups)
	}
}

func TestUpdateRollsBackWhenTheServiceFailsToStart(t *testing.T) {
	installed, published := []byte("installed"), []byte("published")
	f := newUpdateFixture(t, installed, published)
	f.commands.active = false

	if code := runUpdate(f.env, false); code != 1 {
		t.Fatalf("a failed start exited %d", code)
	}
	if got, err := os.ReadFile(f.bin); err != nil || !bytes.Equal(got, installed) {
		t.Fatalf("the binary was not restored: %q, %v", got, err)
	}
	msg := f.stderr.String()
	for _, want := range []string{"did not become active", "rolled back", "Job failed"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("stderr lacks %q: %q", want, msg)
		}
	}
	stops, starts, checks := 0, 0, 0
	for _, call := range f.commands.calls {
		switch {
		case strings.HasPrefix(call, "systemctl stop "):
			stops++
		case strings.HasPrefix(call, "systemctl start "):
			starts++
		case strings.HasPrefix(call, "systemctl is-active "):
			checks++
		}
	}
	if stops != 2 || starts != 2 || checks != updateActiveAttempts {
		t.Fatalf("stops=%d starts=%d checks=%d: %q", stops, starts, checks, f.commands.calls)
	}
}

func TestUpdateRequiresRootUnlessChecking(t *testing.T) {
	installed, published := []byte("installed"), []byte("published")
	f := newUpdateFixture(t, installed, published)
	f.env.getuid = func() int { return 1000 }

	if code := runUpdate(f.env, false); code != 1 {
		t.Fatalf("a non-root update exited %d", code)
	}
	msg := f.stderr.String()
	if !strings.Contains(msg, "root") || !strings.Contains(msg, "sudo") {
		t.Fatalf("the refusal lacks root/sudo: %q", msg)
	}
	if len(f.commands.calls) != 0 {
		t.Fatalf("a refused update ran %q", f.commands.calls)
	}
	if got, err := os.ReadFile(f.bin); err != nil || !bytes.Equal(got, installed) {
		t.Fatalf("a refused update changed the binary: %q, %v", got, err)
	}

	f.stdout.Reset()
	f.stderr.Reset()
	if code := runUpdate(f.env, true); code != 1 {
		t.Fatalf("a non-root --check exited %d", code)
	}
	if !strings.Contains(f.stdout.String(), "update available") {
		t.Fatalf("--check stdout = %q", f.stdout.String())
	}
	if strings.Contains(f.stderr.String(), "root") {
		t.Fatalf("--check refused as non-root: %q", f.stderr.String())
	}
}

func TestVersionCommandPrintsTheBuildVersion(t *testing.T) {
	saved := version
	t.Cleanup(func() { version = saved })
	for _, want := range []string{"9.9.9", "dev"} {
		version = want
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), []string{"version"}, &stdout, &stderr); code != 0 {
			t.Fatalf("version exited %d: %s", code, stderr.String())
		}
		if got := stdout.String(); got != "jijm-host "+want+"\n" {
			t.Fatalf("version printed %q, want %q", got, "jijm-host "+want+"\n")
		}
	}
}

func TestUpdateEnvReadsEnvironmentOverrides(t *testing.T) {
	t.Run("overrides", func(t *testing.T) {
		t.Setenv("JIJM_HOST_RELEASE_BASE", "https://example.com/releases/host-latest/")
		t.Setenv("JIJM_HOST_BIN", "/opt/jijm-host")
		t.Setenv("JIJM_HOST_SERVICE", "jijm-host-test")
		env := newUpdateEnv(io.Discard, io.Discard)
		if env.base != "https://example.com/releases/host-latest" {
			t.Fatalf("base = %q", env.base)
		}
		if env.bin != "/opt/jijm-host" {
			t.Fatalf("bin = %q", env.bin)
		}
		if env.service != "jijm-host-test" {
			t.Fatalf("service = %q", env.service)
		}
	})

	t.Run("defaults", func(t *testing.T) {
		t.Setenv("JIJM_HOST_RELEASE_BASE", "")
		t.Setenv("JIJM_HOST_BIN", "")
		t.Setenv("JIJM_HOST_SERVICE", "")
		env := newUpdateEnv(io.Discard, io.Discard)
		if env.base != defaultHostReleaseBase {
			t.Fatalf("base = %q", env.base)
		}
		if env.bin != "" {
			t.Fatalf("bin = %q, want the empty default so ExecStart is read", env.bin)
		}
		if env.service != defaultHostService {
			t.Fatalf("service = %q", env.service)
		}
		if env.arch == "" {
			t.Fatal("arch is empty")
		}
	})
}

func TestExecStartPathParsesSystemdOutput(t *testing.T) {
	cases := map[string]string{
		"{ path=/usr/local/bin/jijm-host ; argv[]=/usr/local/bin/jijm-host run ; ignore_errors=no ; start_time=[n/a] ; stop_time=[n/a] ; pid=379 ; code=(null) ; status=0/0 }": "/usr/local/bin/jijm-host",
		"{ path= ; argv[]=/home/apple115/jijm-host/jijm-host run ; ignore_errors=no ; start_time=[n/a] ; stop_time=[n/a] ; pid=380 ; code=(null) ; status=0/0 }":               "/home/apple115/jijm-host/jijm-host",
		"": "",
	}
	for in, want := range cases {
		if got := execStartPath(in); got != want {
			t.Errorf("execStartPath(%q) = %q, want %q", in, got, want)
		}
	}
}
