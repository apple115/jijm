package hc

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// stubHCLookup replaces the filesystem, PATH and HOME seams for one test.
func stubHCLookup(t *testing.T, exists func(string) bool, lookup func(string) (string, error), home string) {
	t.Helper()
	oldExists, oldLookup, oldHome := fileExists, lookupPath, userHomeDir
	t.Cleanup(func() { fileExists, lookupPath, userHomeDir = oldExists, oldLookup, oldHome })
	fileExists = exists
	lookupPath = lookup
	userHomeDir = func() (string, error) { return home, nil }
}

func TestFindHCPriority(t *testing.T) {
	home := "/home/tester"
	present := map[string]bool{
		"/env/hc":                    true,
		"/home/tester/.local/bin/hc": true,
		"/opt/homebrew/bin/hc":       true,
		"/usr/local/bin/hc":          true,
	}
	stubHCLookup(t,
		func(p string) bool { return present[filepath.Clean(p)] },
		func(string) (string, error) { return "/path/hc", nil },
		home,
	)
	t.Setenv("JIJM_HC", "/env/hc")

	// JIJM_HC beats the saved path and PATH.
	if got, err := Find("/saved/hc"); err != nil || got != "/env/hc" {
		t.Fatalf("env: %q, %v", got, err)
	}

	// The saved path beats PATH.
	t.Setenv("JIJM_HC", "")
	saved := filepath.Join(t.TempDir(), "hc")
	if err := os.WriteFile(saved, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	present[saved] = true
	if got, err := Find(saved); err != nil || got != saved {
		t.Fatalf("settings: %q, %v", got, err)
	}

	// PATH beats the fixed directories.
	if got, err := Find(""); err != nil || got != "/path/hc" {
		t.Fatalf("PATH: %q, %v", got, err)
	}

	// With PATH silent, Homebrew is the first fixed directory.
	stubHCLookup(t,
		func(p string) bool { return present[filepath.Clean(p)] },
		func(string) (string, error) { return "", exec.ErrNotFound },
		home,
	)
	if got, err := Find(""); err != nil || got != "/opt/homebrew/bin/hc" {
		t.Fatalf("fixed: %q, %v", got, err)
	}
	if got := FindPath(); got != "/opt/homebrew/bin/hc" {
		t.Fatalf("FindPath() = %q", got)
	}
}

func TestFindHCMissingErrorIsActionable(t *testing.T) {
	stubHCLookup(t,
		func(string) bool { return false },
		func(string) (string, error) { return "", exec.ErrNotFound },
		"/home/tester",
	)
	t.Setenv("JIJM_HC", "")

	_, err := Find("")
	if !errors.Is(err, ErrHCPath) {
		t.Fatalf("error %v is not ErrHCPath", err)
	}
	for _, want := range []string{"在设置里指定 hc 路径", "已搜索", "/opt/homebrew/bin/hc", "/usr/bin/hc"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
	if got := FindPath(); got != "" {
		t.Fatalf("FindPath() = %q, want empty", got)
	}
}

func TestFindHCRejectsAMissingExplicitPath(t *testing.T) {
	stubHCLookup(t,
		func(string) bool { return false },
		func(string) (string, error) { return "/path/hc", nil },
		"/home/tester",
	)
	t.Setenv("JIJM_HC", "")

	_, err := Find("/gone/hc")
	if !errors.Is(err, ErrHCPath) || !strings.Contains(err.Error(), "/gone/hc") {
		t.Fatalf("error %v", err)
	}
}
