package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"jijm/internal/core"
	"jijm/internal/hostcore"
	"jijm/internal/wslbridge"
)

func TestResolveEffectiveEnvAndEngineEnvForEngine(t *testing.T) {
	mgr := wslbridge.NewManager(wslbridge.ManagerConfig{
		ListDistros: func(context.Context) []wslbridge.DistroInfo {
			return []wslbridge.DistroInfo{{Name: "Ubuntu", Default: true}}
		},
		Dial: func(_ context.Context, _ string) (*wslbridge.Client, error) {
			c, s := net.Pipe()
			wslbridge.NewServer(s, wslbridge.ServerHandlers{})
			return wslbridge.NewClient(c), nil
		},
	})
	defer mgr.Close()

	rt := &hostRuntime{wsl: &wslRuntimeState{mgr: mgr}}
	ctx := context.Background()

	// Host-global call (empty projectEnv + empty cwd) routes to default WSL env.
	if got := rt.resolveEffectiveEnv(ctx, "", ""); got != "wsl:Ubuntu" {
		t.Fatalf("host-global env = %q, want wsl:Ubuntu", got)
	}
	// Explicit Windows drive path routes to native Windows.
	if got := rt.resolveEffectiveEnv(ctx, "", `C:\Users\dev\repo`); got != "windows" {
		t.Fatalf("windows cwd env = %q, want windows", got)
	}
	// Explicit projectEnv overrides default.
	if got := rt.resolveEffectiveEnv(ctx, "wsl:Debian", "/home/dev/repo"); got != "wsl:Debian" {
		t.Fatalf("explicit env = %q, want wsl:Debian", got)
	}

	// Verify per-engine EngineEnvForEngine scopes cleanly without mutating os.Environ().
	envPath := filepath.Join(t.TempDir(), "engine-env.json")
	t.Setenv("JIJM_ENGINE_ENV", envPath)
	err := core.SaveEngineEnvStore(envPath, []core.EngineEnvEntry{
		{Key: "ANTHROPIC_API_KEY", Value: "sk-ant-test", Enabled: true, Engines: []string{"claude"}},
		{Key: "OPENAI_API_KEY", Value: "sk-oai-test", Enabled: true, Engines: []string{"codex"}},
		{Key: "SHARED_PROXY", Value: "http://127.0.0.1:7890", Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	claudeEnv := hostcore.EngineEnvForEngine("claude")
	if claudeEnv["ANTHROPIC_API_KEY"] != "sk-ant-test" || claudeEnv["SHARED_PROXY"] != "http://127.0.0.1:7890" {
		t.Fatalf("claudeEnv = %+v", claudeEnv)
	}
	if _, leaked := claudeEnv["OPENAI_API_KEY"]; leaked {
		t.Fatalf("codex key leaked into claude env: %+v", claudeEnv)
	}
	if os.Getenv("ANTHROPIC_API_KEY") == "sk-ant-test" {
		t.Fatal("EngineEnvForEngine mutated global process environment")
	}
}
