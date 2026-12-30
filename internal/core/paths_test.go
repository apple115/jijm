package core

import "testing"

func TestHostKindForOS(t *testing.T) {
	cases := map[string]string{
		"darwin":  "macos",
		"ios":     "ios",
		"windows": "windows",
		"linux":   "linux",
		"freebsd": "linux",
	}
	for goos, want := range cases {
		if got := HostKindForOS(goos); got != want {
			t.Errorf("HostKindForOS(%q) = %q, want %q", goos, got, want)
		}
	}
}
