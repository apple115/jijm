package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeDoctorSettings(t *testing.T, dir, hcPath, claudePath string) string {
	t.Helper()
	path := filepath.Join(dir, "settings.json")
	body := `{"hc_path":"` + hcPath + `","claude_path":"` + claudePath + `"}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDoctorReportsMissingRuntime(t *testing.T) {
	dir := t.TempDir()
	settings := writeDoctorSettings(t, dir, "/nonexistent/hc", "/nonexistent/claude")
	t.Setenv("JIJM_DOCS", filepath.Join(dir, "docs"))
	var out, errOut bytes.Buffer
	code := doctorCommand([]string{"--settings", settings}, &out, &errOut)
	if code != 1 {
		t.Fatalf("exit = %d, want 1; out=%s err=%s", code, out.String(), errOut.String())
	}
	for _, want := range []string{"hc", "claude"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output missing %q:\n%s", want, out.String())
		}
	}
}

func TestDoctorReportsReady(t *testing.T) {
	dir := t.TempDir()
	hcPath := filepath.Join(dir, "hc")
	claudePath := filepath.Join(dir, "claude")
	for _, path := range []string{hcPath, claudePath} {
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	settings := writeDoctorSettings(t, dir, hcPath, claudePath)
	docs := filepath.Join(dir, "docs")
	if err := os.MkdirAll(docs, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIJM_DOCS", docs)
	var out, errOut bytes.Buffer
	code := doctorCommand([]string{"--settings", settings}, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit = %d, want 0; out=%s err=%s", code, out.String(), errOut.String())
	}
	for _, want := range []string{"hc", "claude", "docs"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output missing %q:\n%s", want, out.String())
		}
	}
}

func TestDoctorPrintsToolVersion(t *testing.T) {
	dir := t.TempDir()
	hcPath := filepath.Join(dir, "hc")
	claudePath := filepath.Join(dir, "claude")
	for path, body := range map[string]string{
		hcPath:     "#!/bin/sh\necho 'hc 9.9.9'\n",
		claudePath: "#!/bin/sh\necho 'claude 1.2.3'\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	settings := writeDoctorSettings(t, dir, hcPath, claudePath)
	docs := filepath.Join(dir, "docs")
	if err := os.MkdirAll(docs, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIJM_DOCS", docs)
	var out, errOut bytes.Buffer
	code := doctorCommand([]string{"--settings", settings}, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit = %d, want 0; out=%s err=%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "9.9.9") || !strings.Contains(out.String(), "1.2.3") {
		t.Fatalf("output missing tool versions:\n%s", out.String())
	}
}

func TestDoctorWithoutSettingsSucceeds(t *testing.T) {
	dir := t.TempDir()
	hcPath := filepath.Join(dir, "hc")
	claudePath := filepath.Join(dir, "claude")
	for _, path := range []string{hcPath, claudePath} {
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	docs := filepath.Join(dir, "docs")
	if err := os.MkdirAll(docs, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIJM_DOCS", docs)
	t.Setenv("JIJM_HC", hcPath)
	t.Setenv("JIJM_CLAUDE", claudePath)
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "missing.json"))
	var out, errOut bytes.Buffer
	code := doctorCommand(nil, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit = %d, want 0; out=%s err=%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "settings") {
		t.Fatalf("output does not mention settings:\n%s", out.String())
	}
}
