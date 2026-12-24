package sshlogs

import (
	"encoding/base64"
	"path/filepath"
	"testing"
)

func TestSameAliasInSeparateProjects(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "ssh-logs.json")
	fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	for _, project := range []string{"orders", "inventory"} {
		r := Resource{SSHTarget: Target{Address: project + ".example.test:22", User: "logs", Fingerprint: fingerprint}, Sources: map[string]Source{"app": {File: "/var/log/" + project + ".log"}}}
		if err := Save(filename, project, "dev", "test-password", r); err != nil {
			t.Fatal(err)
		}
	}
	for _, project := range []string{"orders", "inventory"} {
		resources, err := resourcesFor(filename, project)
		if err != nil || len(resources) != 1 || resources["dev"].Address != project+".example.test:22" || resources["dev"].Sources["app"].File != "/var/log/"+project+".log" {
			t.Fatalf("unexpected resources for %s: %v", project, err)
		}
	}
}

func TestSaveDockerOnlyAndDelete(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "ssh-logs.json")
	fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	r := Resource{
		SSHTarget: Target{Address: "dev.example.test:22", User: "dev", Fingerprint: fingerprint},
		Docker:    DockerPolicy{Enabled: true, Containers: []string{"api-*", "worker"}, Filter: true},
		MaxLines:  10000,
	}
	if err := Save(filename, "orders", "dev", "secret", r); err != nil {
		t.Fatalf("Save docker-only resource: %v", err)
	}
	got, err := resourcesFor(filename, "orders")
	if err != nil || len(got) != 1 || !got["dev"].Docker.Enabled || resourceMaxLines(got["dev"]) != 10000 {
		t.Fatalf("unexpected resources: %#v, err=%v", got, err)
	}
	if !dockerAllowsContainer(got["dev"].Docker, "api-v2") || !dockerAllowsContainer(got["dev"].Docker, "worker") || dockerAllowsContainer(got["dev"].Docker, "db") || dockerAllowsContainer(got["dev"].Docker, "api;rm") {
		t.Fatalf("unexpected container matching for %#v", got["dev"].Docker)
	}
	if err := Delete(filename, "orders", "dev"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	got, err = resourcesFor(filename, "orders")
	if err != nil || len(got) != 0 {
		t.Fatalf("expected empty after delete, got %#v, err=%v", got, err)
	}
}
