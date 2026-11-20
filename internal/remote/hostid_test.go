package remote

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestChatSummaryHostIDJSONKey(t *testing.T) {
	raw, err := json.Marshal(ChatSummary{ID: "10ffba4f", HostID: "e6963910f70c6a91"})
	if err != nil {
		t.Fatalf("marshal chat summary: %v", err)
	}
	if want := `"hostID":"e6963910f70c6a91"`; !strings.Contains(string(raw), want) {
		t.Fatalf("chat summary = %s, want %s", raw, want)
	}
	if strings.Contains(string(raw), "host_id") {
		t.Fatalf("chat summary used the document key: %s", raw)
	}
}

func TestChatSummaryHostIDOmittedWhenEmpty(t *testing.T) {
	raw, err := json.Marshal(ChatSummary{ID: "10ffba4f"})
	if err != nil {
		t.Fatalf("marshal chat summary: %v", err)
	}
	if strings.Contains(string(raw), "hostID") {
		t.Fatalf("chat summary carried an empty hostID: %s", raw)
	}
}

func TestProjectSummaryHostIDJSONKey(t *testing.T) {
	raw, err := json.Marshal(ProjectSummary{ID: "27caa716", Name: "ai-task-sync-manager",
		HostID: "9d7a82a372d11c27"})
	if err != nil {
		t.Fatalf("marshal project summary: %v", err)
	}
	if want := `"hostID":"9d7a82a372d11c27"`; !strings.Contains(string(raw), want) {
		t.Fatalf("project summary = %s, want %s", raw, want)
	}
	empty, err := json.Marshal(ProjectSummary{ID: "27caa716"})
	if err != nil {
		t.Fatalf("marshal project summary: %v", err)
	}
	if strings.Contains(string(empty), "hostID") {
		t.Fatalf("project summary carried an empty hostID: %s", empty)
	}
}

func TestSnapshotWithoutHostIDDecodes(t *testing.T) {
	body := `{"version":7,` +
		`"chats":[{"id":"10ffba4f","title":"chat","project_id":"27caa716",` +
		`"project_name":"ai-task-sync-manager","updated_ms":1,"preview":"","status":"idle",` +
		`"needs_approval":false,"run_ids":[]}],` +
		`"runs":[],` +
		`"projects":[{"id":"27caa716","name":"ai-task-sync-manager","machine":"local",` +
		`"path":"/Users/u/Develop/ai-task-sync-manager"}]}`
	var snapshot Snapshot
	if err := json.Unmarshal([]byte(body), &snapshot); err != nil {
		t.Fatalf("decode snapshot without hostID: %v", err)
	}
	if len(snapshot.Chats) != 1 || snapshot.Chats[0].HostID != "" {
		t.Fatalf("chats = %+v, want the field empty", snapshot.Chats)
	}
	if len(snapshot.Projects) != 1 || snapshot.Projects[0].HostID != "" {
		t.Fatalf("projects = %+v, want the field empty", snapshot.Projects)
	}

	withField := strings.Replace(body, `"project_id":"27caa716"`,
		`"project_id":"27caa716","hostID":"e6963910f70c6a91"`, 1)
	var decoded Snapshot
	if err := json.Unmarshal([]byte(withField), &decoded); err != nil {
		t.Fatalf("decode snapshot with hostID: %v", err)
	}
	if decoded.Chats[0].HostID != "e6963910f70c6a91" {
		t.Fatalf("chat hostID = %q", decoded.Chats[0].HostID)
	}
}
