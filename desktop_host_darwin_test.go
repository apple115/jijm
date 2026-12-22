//go:build darwin && !ios

package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/remote"
)

func TestBundledHostLaunchdSmoke(t *testing.T) {
	binary := os.Getenv("JIJM_TEST_BUNDLED_HOST")
	if binary == "" {
		t.Skip("set JIJM_TEST_BUNDLED_HOST to a development build's bundled helper")
	}
	dir, err := os.MkdirTemp("/tmp", "jijm-launch-smoke-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "settings.json"))
	t.Setenv("JIJM_DOCS", filepath.Join(dir, "docs"))
	t.Setenv("JIJM_MOBILE", filepath.Join(dir, "mobile.json"))
	t.Setenv("JIJM_HOSTS", filepath.Join(dir, "hosts.json"))
	t.Setenv("JIJM_LOCAL_ENDPOINT", filepath.Join(dir, "host.local.json"))
	t.Setenv("JIJM_LOCAL_SOCKET", filepath.Join(dir, "host.sock"))
	t.Setenv("JIJM_HC", filepath.Join(dir, "missing-hc"))
	var service string
	run := func(ctx context.Context, args ...string) error {
		if args[0] == "print" {
			service = args[1]
		}
		return launchctl(ctx, args...)
	}
	starter, stop := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(func() {
		if service != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := launchctl(ctx, "bootout", service); err != nil {
				t.Errorf("stop isolated host: %v", err)
			}
		}
	})
	err = startDesktopHost(starter, binary, run)
	stop()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		if endpoint, err := remote.ReadLocalEndpoint(core.LocalEndpointPath()); err == nil {
			if endpoint.PID == os.Getpid() {
				t.Fatal("host started inside the desktop process")
			}
			transport := remote.NewLocalTransport(endpoint.Socket)
			defer transport.Close()
			client, err := transport.OpenClient(ctx, remote.ClientConfig{DeviceID: "smoke-desktop"})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if err := client.Call(ctx, "ping", nil, nil); err != nil {
				t.Fatal(err)
			}
			t.Logf("a different process (pid %d) responded after the desktop startup context ended", endpoint.PID)
			return
		}
		select {
		case <-ctx.Done():
			log, _ := os.ReadFile(filepath.Join(dir, "host-runtime", "host.log"))
			t.Fatalf("bundled host never published its address: %s", log)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestDesktopHostAgentUsesTheCurrentWorkspace(t *testing.T) {
	dir := t.TempDir()
	settings := filepath.Join(dir, "work & home", "settings.json")
	t.Setenv("JIJM_SETTINGS", settings)
	t.Setenv("JIJM_LOCAL_SOCKET", filepath.Join(dir, "host.sock"))
	t.Setenv("JIJM_DOCS", filepath.Join(dir, "host data"))
	t.Setenv("JIJM_CLAUDE", filepath.Join(dir, "fixture"))
	t.Setenv("HTTPS_PROXY", "http://192.168.1.1:7890")
	t.Setenv("GODEBUG", "http2client=0")
	bin := filepath.Join(dir, "the app", "jijm-host")
	var bootstrapped string
	launchctl := func(_ context.Context, args ...string) error {
		if args[0] == "print" {
			return os.ErrNotExist
		}
		if len(args) != 3 || args[0] != "bootstrap" {
			t.Fatalf("launchctl invocation = %q", args)
		}
		bootstrapped = args[2]
		return nil
	}
	if err := startDesktopHost(t.Context(), bin, launchctl); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/usr/bin/plutil", "-convert", "json", "-o", "-", bootstrapped).CombinedOutput()
	if err != nil {
		t.Fatalf("launchd plist is invalid: %v %s", err, out)
	}
	var plist struct {
		ProgramArguments     []string
		EnvironmentVariables map[string]string
	}
	if err := json.Unmarshal(out, &plist); err != nil {
		t.Fatal(err)
	}
	if len(plist.ProgramArguments) != 2 || plist.ProgramArguments[0] != bin || plist.ProgramArguments[1] != "run" {
		t.Fatalf("launchd command = %q", plist.ProgramArguments)
	}
	for k, value := range map[string]string{"JIJM_SETTINGS": settings, "JIJM_DOCS": core.LocalDocsDir(),
		"JIJM_LOCAL_SOCKET": core.LocalSocketPath(), "JIJM_CLAUDE": os.Getenv("JIJM_CLAUDE"),
		"HTTPS_PROXY": "http://192.168.1.1:7890", "GODEBUG": "http2client=0"} {
		if got := plist.EnvironmentVariables[k]; got != value {
			t.Fatalf("launchd %s = %q, want %q", k, got, value)
		}
	}
}

func TestDesktopHostKickstartsRegisteredStoppedService(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "settings.json"))
	var kickstarted string
	launchctl := func(_ context.Context, args ...string) error {
		switch args[0] {
		case "print":
			return nil
		case "kickstart":
			kickstarted = args[1]
			return nil
		default:
			t.Fatalf("unexpected launchctl invocation = %q", args)
			return nil
		}
	}
	if err := startDesktopHost(t.Context(), filepath.Join(dir, "jijm-host"), launchctl); err != nil {
		t.Fatal(err)
	}
	if kickstarted == "" {
		t.Fatal("expected registered stopped service to be kickstarted")
	}
}

func TestEnsureBundledHostRestartsStaleManagedHost(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "settings.json"))
	bin := filepath.Join(dir, "Jijm.app", "Contents", "Resources", "jijm-host")

	var calls [][]string
	launch := func(_ context.Context, args ...string) error {
		calls = append(calls, append([]string(nil), args...))
		return nil
	}
	err := ensureBundledHost(
		t.Context(),
		bin,
		func(context.Context) (string, bool) { return "0.1.1-preview.870", true },
		func(context.Context, string) string { return "0.1.1-preview.884" },
		launch,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[0][0] != "print" || !slices.Equal(calls[1][:2], []string{"kickstart", "-k"}) {
		t.Fatalf("launchctl calls = %q, want print then kickstart -k", calls)
	}
}

func TestEnsureBundledHostRewritesPlistWhenBinaryPathChanged(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "settings.json"))
	oldBin := filepath.Join(dir, "Downloads", "Jijm.app", "Contents", "Resources", "jijm-host")
	newBin := filepath.Join(dir, "Applications", "Jijm.app", "Contents", "Resources", "jijm-host")

	spec, err := resolveDesktopHostSpec(oldBin)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeDesktopHostPlist(spec); err != nil {
		t.Fatal(err)
	}

	var calls [][]string
	launch := func(_ context.Context, args ...string) error {
		calls = append(calls, append([]string(nil), args...))
		return nil
	}
	err = ensureBundledHost(
		t.Context(),
		newBin,
		func(context.Context) (string, bool) { return "0.1.1-preview.870", true },
		func(context.Context, string) string { return "0.1.1-preview.884" },
		launch,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 || calls[0][0] != "print" || calls[1][0] != "bootout" || calls[2][0] != "bootstrap" {
		t.Fatalf("launchctl calls = %q, want print, bootout, bootstrap", calls)
	}
	gotBin, ok := plistProgramPath(spec.plist)
	if !ok || gotBin != newBin {
		t.Fatalf("rewritten plist program = %q (ok=%v), want %q", gotBin, ok, newBin)
	}
}

func TestEnsureBundledHostSkipsUpToDateOrManualHost(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "settings.json"))
	bin := filepath.Join(dir, "jijm-host")

	var called int
	launch := func(_ context.Context, args ...string) error {
		called++
		if args[0] == "print" {
			return os.ErrNotExist
		}
		t.Fatalf("unexpected launchctl call %q", args)
		return nil
	}

	// Up-to-date running host only checks whether its managed job points at
	// the current binary; with no matching plist it is left alone.
	if err := ensureBundledHost(
		t.Context(), bin,
		func(context.Context) (string, bool) { return "0.1.1-preview.884", true },
		func(context.Context, string) string { return "0.1.1-preview.884" },
		launch,
	); err != nil {
		t.Fatal(err)
	}
	if called != 1 {
		t.Fatalf("up-to-date host invoked launchctl %d times, want 1 print probe", called)
	}
	called = 0

	// Stale running host with no launchd job (manually started) is left alone.
	if err := ensureBundledHost(
		t.Context(), bin,
		func(context.Context) (string, bool) { return "0.1.1-preview.870", true },
		func(context.Context, string) string { return "0.1.1-preview.884" },
		launch,
	); err != nil {
		t.Fatal(err)
	}
	if called != 1 {
		t.Fatalf("manual host invoked launchctl %d times, want 1 print probe", called)
	}
}

type probeTestBackend struct{ remote.Backend }

func (probeTestBackend) Snapshot() remote.Snapshot { return remote.Snapshot{} }

func TestProbeLocalHostVersionReadsServerHello(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "jijm-probe-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "host.sock")
	epPath := filepath.Join(dir, "host.local.json")
	t.Setenv("JIJM_LOCAL_ENDPOINT", epPath)

	srv := remote.New(remote.Config{Version: "0.1.1-preview.870"}, probeTestBackend{}, nil)
	if err := srv.StartLocal(sock); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	if err := remote.WriteLocalEndpoint(epPath, remote.LocalEndpoint{
		Socket: sock, WorkspaceID: "ws-1", HostID: "host-1", HostKind: "macos", PID: os.Getpid(),
	}); err != nil {
		t.Fatal(err)
	}

	got, alive := probeLocalHostVersion(t.Context())
	if !alive || got != "0.1.1-preview.870" {
		t.Fatalf("probeLocalHostVersion() = (%q, %v), want (0.1.1-preview.870, true)", got, alive)
	}
	if v := parseHostVersionOutput("jijm-host 0.1.1-preview.884\n"); v != "0.1.1-preview.884" {
		t.Fatalf("parseHostVersionOutput = %q", v)
	}
	if strings.TrimSpace(got) == "0.1.1-preview.884" || !hostNeedsRestart(got, "0.1.1-preview.884") {
		t.Fatal("expected stale preview version to require restart")
	}
}
