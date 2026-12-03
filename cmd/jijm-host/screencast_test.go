package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestPermissionsRejectsMissingAction(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := permissionsCommand(nil, &stdout, &stderr); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "permissions status|request") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestPermissionsReportsStates(t *testing.T) {
	for _, action := range []string{"status", "request"} {
		t.Run(action, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := permissionsCommand([]string{action}, &stdout, &stderr)
			if code != 0 && code != 1 {
				t.Fatalf("exit = %d", code)
			}
			if !strings.Contains(stdout.String(), "screen recording: ") {
				t.Fatalf("stdout = %q", stdout.String())
			}
		})
	}
}
