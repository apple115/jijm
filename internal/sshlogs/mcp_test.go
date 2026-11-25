package sshlogs

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPProjectBridge(t *testing.T) {
	policy := filepath.Join(t.TempDir(), "ssh-logs.json")
	if err := os.WriteFile(policy, []byte(`{"targets":{"dev":{"project_ids":["orders"],"sources":{"app":{"file":"/var/log/orders.log"}}},"private":{"project_ids":["billing"],"sources":{"db":{"file":"/var/log/db.log"}}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	call := func(ctx context.Context, tool ToolCall) (string, error) {
		return runTool(ctx, policy, "orders", tool)
	}
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_sources","arguments":{}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"query_logs","arguments":{"target":"private","query":"tail db"}}}
`)
	var output bytes.Buffer
	if err := ServeMCP(t.Context(), input, &output, call); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(&output)
	for id := 1; id <= 4; id++ {
		var result struct {
			ID     int
			Result json.RawMessage
		}
		if err := decoder.Decode(&result); err != nil || result.ID != id {
			t.Fatalf("result %d: %#v %v", id, result, err)
		}
		got := string(result.Result)
		switch id {
		case 1:
			if !strings.Contains(got, "2025-06-18") {
				t.Fatal(got)
			}
		case 2:
			if !strings.Contains(got, "query_logs") {
				t.Fatal(got)
			}
		case 3:
			if !strings.Contains(got, "dev") || strings.Contains(got, "private") {
				t.Fatal(got)
			}
		case 4:
			if !strings.Contains(got, "unavailable to this project") {
				t.Fatal(got)
			}
		}
	}
}

func TestBridgeAuditsDeniedQuery(t *testing.T) {
	dir := t.TempDir()
	policy := filepath.Join(dir, "ssh-logs.json")
	if err := os.WriteFile(policy, []byte(`{"targets":{"dev":{"project_ids":["orders"],"sources":{"app":{"file":"/var/log/orders.log"}}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"query_logs","arguments":{"target":"dev","query":"tail missing"}}`))
	req.Header.Set("Authorization", "Bearer test-token")
	out := httptest.NewRecorder()
	bridgeHandler(policy, "orders", "chat-1", "test-token", func(context.Context) bool { return true }).ServeHTTP(out, req)
	callError := out.Body.String()
	if out.Code != http.StatusUnprocessableEntity || !strings.Contains(callError, "unavailable to this project") {
		t.Fatalf("status %d: %s", out.Code, callError)
	}

	entries, err := Recent(filepath.Join(dir, "ssh-logs.audit.jsonl"), "orders", "dev")
	if err != nil || len(entries) != 1 || entries[0].Status != "denied" || !strings.Contains(callError, entries[0].ID) {
		t.Fatalf("audit = %#v, error = %v", entries, err)
	}
}

func TestBridgeAuditsDeniedDockerContainer(t *testing.T) {
	dir := t.TempDir()
	policy := filepath.Join(dir, "ssh-logs.json")
	if err := os.WriteFile(policy, []byte(`{"projects":{"orders":{"dev":{"docker":{"enabled":true,"containers":["api-*"],"filter":true}}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"docker_logs","arguments":{"target":"dev","container":"db-prod","lines":100}}`))
	req.Header.Set("Authorization", "Bearer test-token")
	out := httptest.NewRecorder()
	bridgeHandler(policy, "orders", "chat-1", "test-token", func(context.Context) bool { return true }).ServeHTTP(out, req)
	if out.Code != http.StatusUnprocessableEntity || !strings.Contains(out.Body.String(), "not allowed") {
		t.Fatalf("status %d: %s", out.Code, out.Body.String())
	}
	entries, err := Recent(filepath.Join(dir, "ssh-logs.audit.jsonl"), "orders", "dev")
	if err != nil || len(entries) != 1 || entries[0].Status != "denied" || entries[0].Source != "docker:db-prod" {
		t.Fatalf("audit = %#v, error = %v", entries, err)
	}
}
