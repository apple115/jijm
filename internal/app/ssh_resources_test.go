package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/sshlogs"
)

func waitSSHCallback(t *testing.T, posted chan func(), done func() bool) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for !done() {
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatal("timed out waiting for SSH resource async callback")
		}
	}
}

func TestSSHResourceLocalLoadSaveDeleteAndAudit(t *testing.T) {
	dir := t.TempDir()
	settingsFile := filepath.Join(dir, "settings.json")
	t.Setenv("JIJM_SETTINGS", settingsFile)
	config := filepath.Join(dir, "ssh-logs.json")

	fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))

	err := sshlogs.Save(config, "proj-1", "prod", "secret", sshlogs.Resource{
		Target: sshlogs.Target{
			Address:     "10.0.0.5:22",
			User:        "ops",
			Fingerprint: fingerprint,
		},
		Docker: sshlogs.DockerPolicy{Enabled: true},
	})
	if err != nil {
		t.Fatalf("seed ssh resource: %v", err)
	}

	a := New("")
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	f := &sshResourcePanel{project: "proj-1"}

	a.loadLocalSSHResources(f)
	waitSSHCallback(t, posted, func() bool { return !f.localLoading && f.localLoaded })
	if f.localErr != "" {
		t.Fatalf("loadLocalSSHResources error: %s", f.localErr)
	}
	rows := f.resourceRows()
	if len(rows) != 1 || rows[0].id != "prod" {
		t.Fatalf("unexpected resource rows: %+v", rows)
	}

	f.openNewEditor()
	f.id = "staging"
	f.address = "10.0.0.6"
	f.port = "2222"
	f.user = "deploy"
	f.password = "secret2"
	f.fingerprint = fingerprint
	a.saveSSHResource(f)
	if f.notice != "已保存" {
		t.Fatalf("expected save notice 已保存, got %q", f.notice)
	}
	waitSSHCallback(t, posted, func() bool { return !f.localLoading && f.localLoaded })
	rows = f.resourceRows()
	if len(rows) != 2 {
		t.Fatalf("expected 2 resources after save, got %+v", rows)
	}

	auditPath := filepath.Join(dir, "ssh-logs.audit.jsonl")
	now := time.Now().UTC()
	var buf bytes.Buffer
	for _, entry := range []sshlogs.AuditEntry{
		{ID: "ssh-1", Time: now, Project: "proj-1", Target: "prod", Status: "success", Duration: 12, Command: "docker ps -a"},
		{ID: "ssh-2", Time: now, Project: "proj-1", Target: "prod", Status: "failed", Duration: 5, Source: "app", Error: "timeout"},
	} {
		line, err := json.Marshal(entry)
		if err != nil {
			t.Fatalf("marshal audit: %v", err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(auditPath, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write audit: %v", err)
	}

	f.closeEditor()
	f.openEditEditor("prod")
	f.selectTab(2)
	a.loadLocalSSHAudit(f)
	waitSSHCallback(t, posted, func() bool { return !f.localAuditBusy && f.localAuditLoaded })
	if f.localAuditErr != "" {
		t.Fatalf("loadLocalSSHAudit error: %s", f.localAuditErr)
	}
	if len(f.auditRows()) != 2 {
		t.Fatalf("expected 2 audit rows, got %+v", f.auditRows())
	}
	f.operation = "ssh-2"
	filtered := f.auditRows()
	if len(filtered) != 1 || filtered[0].command != "app" || filtered[0].errText != "timeout" {
		t.Fatalf("unexpected filtered audit rows: %+v", filtered)
	}

	f.selectTab(0)
	a.deleteSSHResource(f)
	waitSSHCallback(t, posted, func() bool { return !f.localLoading && f.localLoaded })
	rows = f.resourceRows()
	if len(rows) != 1 || rows[0].id != "staging" {
		t.Fatalf("expected only staging after delete, got %+v", rows)
	}
}
