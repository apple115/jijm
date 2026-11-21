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
		r := Resource{Target: Target{Address: project + ".example.test:22", User: "logs", Fingerprint: fingerprint}, Sources: map[string]Source{"app": {File: "/var/log/" + project + ".log"}}}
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
