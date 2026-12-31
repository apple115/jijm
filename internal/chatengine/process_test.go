package chatengine

import (
	"context"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestProcessDropsEventsAfterExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p, err := startProcess(ctx, Codex, fixtureCLI(t, "exit 0"), nil, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	go p.run(func([]byte) {}, func(error) {})
	for range p.Events() {
	}
	for range 32 {
		p.emit(Event{Kind: ModelList})
	}
}

func TestAgyEnvDisablesHTTP2ClientByDefault(t *testing.T) {
	if got := agyEnv([]string{"PATH=/bin"}); !slices.Equal(got, []string{"PATH=/bin", "GODEBUG=http2client=0"}) {
		t.Fatalf("agyEnv without GODEBUG = %q", got)
	}
	if got := agyEnv([]string{"GODEBUG=asyncpreemptoff=1"}); !slices.Equal(got, []string{"GODEBUG=asyncpreemptoff=1,http2client=0"}) {
		t.Fatalf("agyEnv with existing GODEBUG = %q", got)
	}
	if got := agyEnv([]string{"GODEBUG=http2client=1"}); !slices.Equal(got, []string{"GODEBUG=http2client=1"}) {
		t.Fatalf("agyEnv with explicit http2client = %q", got)
	}
}

func TestWithStandardPathAddsToolDirs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix PATH")
	}
	t.Setenv("HOME", "/fake/home")
	sep := string(os.PathListSeparator)
	want := strings.Join([]string{
		"/fake/home/.local/bin", "/fake/home/bin", "/fake/home/.npm-global/bin", "/fake/home/.bun/bin",
		"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin",
	}, sep)
	got := withStandardPath([]string{"HOME=/fake/home", "PATH=/usr/bin:/bin"})
	if !slices.Contains(got, "PATH="+want) {
		t.Fatalf("enriched PATH = %q, want %q", got, "PATH="+want)
	}
	doubled := withStandardPath([]string{"PATH=/opt/homebrew/bin:/usr/local/bin:/usr/bin"})
	if !slices.Contains(doubled, "PATH=/fake/home/.local/bin:/fake/home/bin:/fake/home/.npm-global/bin:/fake/home/.bun/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin") {
		t.Fatalf("existing dirs duplicated = %q", doubled)
	}
}

func TestWithEnvVarAndStartProcessSetsJijmClient(t *testing.T) {
	if got := withEnvVar([]string{"PATH=/bin"}, "JIJM_CLIENT", "1"); !slices.Equal(got, []string{"PATH=/bin", "JIJM_CLIENT=1"}) {
		t.Fatalf("append = %q", got)
	}
	if got := withEnvVar([]string{"JIJM_CLIENT=0", "PATH=/bin", "JIJM_CLIENT=old"}, "JIJM_CLIENT", "1"); !slices.Equal(got, []string{"JIJM_CLIENT=1", "PATH=/bin"}) {
		t.Fatalf("override = %q", got)
	}
	t.Setenv("JIJM_CLIENT", "0")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p, err := startProcess(ctx, Codex, fixtureCLI(t, `printf '%s' "$JIJM_CLIENT"`), nil, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(p.stdout)
	if err != nil {
		t.Fatal(err)
	}
	go p.run(func([]byte) {}, func(error) {})
	for range p.Events() {
	}
	if got := strings.TrimSpace(string(out)); got != "1" {
		t.Fatalf("child JIJM_CLIENT = %q, want %q", got, "1")
	}
}
