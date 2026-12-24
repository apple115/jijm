//go:build darwin

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnclosingAppBundleFindsOuterJijm(t *testing.T) {
	root := t.TempDir()
	outer := filepath.Join(root, "jijm.app")
	host := filepath.Join(outer, "Contents", "Resources", "jijm-host.app")
	exe := filepath.Join(host, "Contents", "MacOS", "jijm-host")
	for _, file := range []string{
		filepath.Join(outer, "Contents", "Info.plist"),
		exe,
	} {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := filepath.EvalSymlinks(outer)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := enclosingAppBundle(exe)
	if !ok || got != want {
		t.Fatalf("enclosingAppBundle(%q) = %q, %v; want %q, true", exe, got, ok, want)
	}
	standalone := filepath.Join(root, "jijm-host.app", "Contents", "MacOS", "jijm-host")
	if _, ok := enclosingAppBundle(standalone); ok {
		t.Fatal("a standalone host app must not resolve to an outer app")
	}
}
