package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// mainGroupTestBackend is a Backend that also serves the optional main-group
// interface. It records every call so a test can see exactly what the wire
// asked the host to do.
type mainGroupTestBackend struct {
	Backend
	mu            sync.Mutex
	snapshot      MainGroupSnapshotResult
	snapshotErr   error
	sendResult    MainGroupSendResult
	sendErr       error
	snapshotCalls []MainGroupSnapshotParams
	sendCalls     []mainGroupSendCall
	rememberCalls []mainGroupRememberCall
	rememberRes   MainGroupRememberResult
	rememberErr   error
	noteCalls     []mainGroupRememberNoteCall
	noteRes       MainGroupRememberResult
	noteErr       error
}

type mainGroupSendCall struct {
	deviceID string
	params   MainGroupSendParams
}

type mainGroupRememberCall struct {
	deviceID string
	params   MainGroupRememberParams
}

type mainGroupRememberNoteCall struct {
	deviceID string
	params   MainGroupRememberNoteParams
}

func (b *mainGroupTestBackend) MainGroupSnapshot(params MainGroupSnapshotParams) (MainGroupSnapshotResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.snapshotCalls = append(b.snapshotCalls, params)
	return b.snapshot, b.snapshotErr
}

func (b *mainGroupTestBackend) MainGroupSend(deviceID string, params MainGroupSendParams) (MainGroupSendResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sendCalls = append(b.sendCalls, mainGroupSendCall{deviceID: deviceID, params: params})
	if b.sendErr != nil {
		return MainGroupSendResult{}, b.sendErr
	}
	return b.sendResult, nil
}

func (b *mainGroupTestBackend) MainGroupRemember(deviceID string, params MainGroupRememberParams) (MainGroupRememberResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rememberCalls = append(b.rememberCalls, mainGroupRememberCall{deviceID: deviceID, params: params})
	if b.rememberErr != nil {
		return MainGroupRememberResult{}, b.rememberErr
	}
	return b.rememberRes, nil
}

func (b *mainGroupTestBackend) MainGroupRememberNote(deviceID string, params MainGroupRememberNoteParams) (MainGroupRememberResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.noteCalls = append(b.noteCalls, mainGroupRememberNoteCall{deviceID: deviceID, params: params})
	if b.noteErr != nil {
		return MainGroupRememberResult{}, b.noteErr
	}
	return b.noteRes, nil
}

func (b *mainGroupTestBackend) calls() ([]MainGroupSnapshotParams, []mainGroupSendCall) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]MainGroupSnapshotParams(nil), b.snapshotCalls...),
		append([]mainGroupSendCall(nil), b.sendCalls...)
}

func (b *mainGroupTestBackend) setSnapshot(result MainGroupSnapshotResult, err error) {
	b.mu.Lock()
	b.snapshot, b.snapshotErr = result, err
	b.mu.Unlock()
}

func (b *mainGroupTestBackend) setSend(result MainGroupSendResult, err error) {
	b.mu.Lock()
	b.sendResult, b.sendErr = result, err
	b.mu.Unlock()
}

// noMainGroupBackend hides the optional interface behind the plain Backend
// interface, so the host answers main-group.* with unsupported exactly like a
// build that predates the feature.
type noMainGroupBackend struct{ Backend }

func newMainGroupTestBackend() *mainGroupTestBackend {
	return &mainGroupTestBackend{Backend: newFakeBackend()}
}

func decodeMainGroupSnapshot(t *testing.T, raw json.RawMessage) MainGroupSnapshotResult {
	t.Helper()
	var result MainGroupSnapshotResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	return result
}

func decodeMainGroupSend(t *testing.T, raw json.RawMessage) MainGroupSendResult {
	t.Helper()
	var result MainGroupSendResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decode send result: %v", err)
	}
	return result
}

func TestServerMainGroupSnapshotRoundTrip(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.setSnapshot(MainGroupSnapshotResult{
		WorkspaceID: "ws-1",
		ProjectID:   "proj-1",
		Entries: []MainGroupEntry{
			{
				ID: "entry-1", CreatedMS: 100, Kind: "user", Text: "大家好",
				ProjectID: "proj-1", BotID: "bot-1", BotName: "小明",
				SourceChatID: "chat-1", SourceItemID: "item-1",
			},
			{ID: "entry-2", CreatedMS: 200, Kind: "event", Text: "加入了"},
		},
		Members: []MainGroupMember{{
			ProjectID: "proj-1", ProjectName: "jijm", BotID: "bot-1", Name: "小明",
		}},
	}, nil)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "main-group.snapshot", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("main-group.snapshot failed: %+v", resp.Error)
	}
	result := decodeMainGroupSnapshot(t, resp.Result)
	if result.WorkspaceID != "ws-1" {
		t.Fatalf("workspace id = %q, want ws-1", result.WorkspaceID)
	}
	if result.ProjectID != "proj-1" {
		t.Fatalf("project id = %q, want proj-1", result.ProjectID)
	}
	if len(result.Entries) != 2 {
		t.Fatalf("entries = %+v", result.Entries)
	}
	first := result.Entries[0]
	if first.ID != "entry-1" || first.CreatedMS != 100 || first.Kind != "user" || first.Text != "大家好" ||
		first.ProjectID != "proj-1" || first.BotID != "bot-1" || first.BotName != "小明" ||
		first.SourceChatID != "chat-1" || first.SourceItemID != "item-1" {
		t.Fatalf("entry 0 = %+v", first)
	}
	if result.Entries[1].Kind != "event" || result.Entries[1].ProjectID != "" {
		t.Fatalf("entry 1 = %+v", result.Entries[1])
	}
	if len(result.Members) != 1 || result.Members[0].BotID != "bot-1" {
		t.Fatalf("members = %+v", result.Members)
	}
	if result.Truncated {
		t.Fatal("truncated = true for a complete snapshot")
	}

	// The reply must not grow a delivery or read concept: the host record is
	// the only truth, and the phone polls the feed instead of tracking peers.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(resp.Result, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"workspace_id", "entries", "members"} {
		if _, ok := fields[key]; !ok {
			t.Fatalf("result is missing %q: %s", key, resp.Result)
		}
	}
	for key := range fields {
		lower := strings.ToLower(key)
		for _, forbidden := range []string{"deliver", "peer", "acked", "receipt", "read"} {
			if strings.Contains(lower, forbidden) {
				t.Fatalf("snapshot carries %q, which would claim delivery state: %s", key, resp.Result)
			}
		}
	}
	if raw := fields["entries"]; len(raw) == 0 || raw[0] != '[' {
		t.Fatalf("entries is not a JSON array: %s", raw)
	}
	if raw := fields["members"]; len(raw) == 0 || raw[0] != '[' {
		t.Fatalf("members is not a JSON array: %s", raw)
	}

	snapshotCalls, _ := backend.calls()
	if len(snapshotCalls) != 1 || snapshotCalls[0] != (MainGroupSnapshotParams{ProjectID: "proj-1", Limit: MainGroupEntriesMax}) {
		t.Fatalf("snapshot calls = %+v", snapshotCalls)
	}
}

func TestServerMainGroupSnapshotPages(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.setSnapshot(MainGroupSnapshotResult{WorkspaceID: "ws-1", Entries: []MainGroupEntry{
		{ID: "entry-old", CreatedMS: 10, Kind: "user", Text: "old"},
	}}, nil)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "main-group.snapshot", map[string]any{"project_id": "proj-1", "before_ms": 5000, "limit": 10})
	if !resp.OK {
		t.Fatalf("main-group.snapshot failed: %+v", resp.Error)
	}
	snapshotCalls, _ := backend.calls()
	if len(snapshotCalls) != 1 || snapshotCalls[0] != (MainGroupSnapshotParams{ProjectID: "proj-1", BeforeMS: 5000, Limit: 10}) {
		t.Fatalf("snapshot calls = %+v", snapshotCalls)
	}

	// A larger limit is clamped to the wire page size, and a zero limit means
	// the default page.
	resp = client.request(t, "main-group.snapshot", map[string]any{"project_id": "proj-1", "limit": 10000})
	if !resp.OK {
		t.Fatalf("main-group.snapshot failed: %+v", resp.Error)
	}
	snapshotCalls, _ = backend.calls()
	if len(snapshotCalls) != 2 || snapshotCalls[1] != (MainGroupSnapshotParams{ProjectID: "proj-1", Limit: MainGroupEntriesMax}) {
		t.Fatalf("snapshot calls = %+v", snapshotCalls)
	}

	for _, params := range []any{
		map[string]any{"project_id": "proj-1", "before_ms": -1},
		map[string]any{"project_id": "proj-1", "limit": -1},
		map[string]any{"project_id": "proj-1", "before_ms": "yesterday"},
		map[string]any{"before_ms": -1},
	} {
		bad := client.request(t, "main-group.snapshot", params)
		if bad.OK || bad.Error == nil || bad.Error.Code != "bad_request" {
			t.Fatalf("params=%v = %+v, want bad_request", params, bad.Error)
		}
	}
	snapshotCalls, _ = backend.calls()
	if len(snapshotCalls) != 2 {
		t.Fatalf("invalid params reached the backend: %+v", snapshotCalls)
	}
}

func TestServerMainGroupSnapshotKeepsNewestEntries(t *testing.T) {
	backend := newMainGroupTestBackend()
	entries := make([]MainGroupEntry, 0, MainGroupEntriesMax+50)
	for i := 0; i < MainGroupEntriesMax+50; i++ {
		entries = append(entries, MainGroupEntry{
			ID: fmt.Sprintf("entry-%03d", i), CreatedMS: int64(i), Kind: "user", Text: "消息",
		})
	}
	backend.setSnapshot(MainGroupSnapshotResult{WorkspaceID: "ws-1", Entries: entries}, nil)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "main-group.snapshot", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("main-group.snapshot failed: %+v", resp.Error)
	}
	result := decodeMainGroupSnapshot(t, resp.Result)
	if len(result.Entries) != MainGroupEntriesMax {
		t.Fatalf("entries = %d, want %d", len(result.Entries), MainGroupEntriesMax)
	}
	if !result.Truncated {
		t.Fatal("truncated = false, want true")
	}
	wantFirst := MainGroupEntriesMax + 50 - MainGroupEntriesMax
	if result.Entries[0].ID != fmt.Sprintf("entry-%03d", wantFirst) {
		t.Fatalf("first entry = %q, want the oldest entry of the newest page", result.Entries[0].ID)
	}
	if result.Entries[len(result.Entries)-1].ID != "entry-249" {
		t.Fatalf("last entry = %q, want entry-249", result.Entries[len(result.Entries)-1].ID)
	}
	if result.OldestCreatedMS != int64(wantFirst) {
		t.Fatalf("oldest created_ms = %d, want %d", result.OldestCreatedMS, wantFirst)
	}
	if result.Members == nil {
		t.Fatal("members must be an array")
	}
}

func TestServerMainGroupSnapshotClipsAndBudgets(t *testing.T) {
	backend := newMainGroupTestBackend()
	entries := make([]MainGroupEntry, 0, MainGroupEntriesMax)
	for i := 0; i < MainGroupEntriesMax; i++ {
		entries = append(entries, MainGroupEntry{
			ID:        fmt.Sprintf("entry-%03d", i),
			CreatedMS: int64(i),
			Kind:      "bot",
			Text:      strings.Repeat("长", (MainGroupEntryTextMax/3)+200),
			BotName:   "助手",
		})
	}
	backend.setSnapshot(MainGroupSnapshotResult{WorkspaceID: "ws-1", Entries: entries}, nil)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "main-group.snapshot", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("main-group.snapshot failed: %+v", resp.Error)
	}
	if len(resp.Result) > MainGroupResultBudgetBytes {
		t.Fatalf("encoded snapshot is %d bytes, budget %d", len(resp.Result), MainGroupResultBudgetBytes)
	}
	result := decodeMainGroupSnapshot(t, resp.Result)
	if !result.Truncated {
		t.Fatal("truncated = false, want true")
	}
	if len(result.Entries) == 0 || len(result.Entries) >= MainGroupEntriesMax {
		t.Fatalf("entries = %d, want the budget to trim the oldest rows", len(result.Entries))
	}
	if result.Entries[len(result.Entries)-1].ID != fmt.Sprintf("entry-%03d", MainGroupEntriesMax-1) {
		t.Fatalf("newest entry = %q, want the newest row kept", result.Entries[len(result.Entries)-1].ID)
	}
	if got := result.Entries[0].CreatedMS; got != result.OldestCreatedMS {
		t.Fatalf("oldest created_ms = %d, want the first kept row's %d", result.OldestCreatedMS, got)
	}
	firstText := result.Entries[0].Text
	if len(firstText) > MainGroupEntryTextMax+len("…") {
		t.Fatalf("entry text = %d bytes, cap %d", len(firstText), MainGroupEntryTextMax)
	}
	if !strings.HasSuffix(firstText, "…") {
		t.Fatal("clipped entry text is not marked")
	}
}

func TestServerMainGroupSnapshotUnsupportedWithoutBackend(t *testing.T) {
	srv, device, certPEM := newTestServerWith(t, noMainGroupBackend{newFakeBackend()})
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "main-group.snapshot", map[string]any{"project_id": "proj-1"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("main-group.snapshot = %+v, want unsupported", resp.Error)
	}
}

func TestServerMainGroupSendRoundTrip(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.setSend(MainGroupSendResult{Accepted: true}, nil)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	const id = "Entry-1_2:3.4"
	const text = "第一行\n第二行  "
	resp := client.request(t, "main-group.send", map[string]any{
		"id": id, "text": text, "project_id": "proj-1", "bot_id": "bot-1",
	})
	if !resp.OK {
		t.Fatalf("main-group.send failed: %+v", resp.Error)
	}
	result := decodeMainGroupSend(t, resp.Result)
	if !result.Accepted || result.Error != nil {
		t.Fatalf("send result = %+v, want accepted with no error", result)
	}
	if raw := string(resp.Result); strings.Contains(raw, `"error"`) {
		t.Fatalf("accepted reply carries an error: %s", raw)
	}
	_, sendCalls := backend.calls()
	want := mainGroupSendCall{
		deviceID: device.ID,
		params: MainGroupSendParams{
			ID: id, Text: text, ProjectID: "proj-1", BotID: "bot-1",
		},
	}
	if len(sendCalls) != 1 || sendCalls[0] != want {
		t.Fatalf("send calls = %+v, want %+v", sendCalls, want)
	}
}

func TestServerMainGroupSendPermitsUnaddressed(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.setSend(MainGroupSendResult{Accepted: true}, nil)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "main-group.send", map[string]any{"project_id": "proj-1", "id": "entry-1", "text": "大家好"})
	if !resp.OK {
		t.Fatalf("unaddressed send failed: %+v", resp.Error)
	}
	// A whitespace-only project is not a project.
	resp = client.request(t, "main-group.send", map[string]any{
		"id": "entry-2", "text": "大家好", "project_id": "  ", "bot_id": "\t",
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("whitespace project = %+v, want bad_request", resp.Error)
	}
	_, sendCalls := backend.calls()
	if len(sendCalls) != 1 {
		t.Fatalf("send calls = %+v", sendCalls)
	}
	for i, call := range sendCalls {
		if call.params.ProjectID != "proj-1" || call.params.BotID != "" {
			t.Fatalf("call %d target = %q/%q, want this project's plain message", i, call.params.ProjectID, call.params.BotID)
		}
	}
}

func TestServerMainGroupSendRequiresProjectAndABotForTargets(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.setSend(MainGroupSendResult{Accepted: true}, nil)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	for _, params := range []map[string]any{
		{"id": "entry-2", "text": "hi", "bot_id": "bot-1"},
		{"id": "entry-4", "text": "hi"},
	} {
		resp := client.request(t, "main-group.send", params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("params=%v = %+v, want bad_request", params, resp.Error)
		}
	}
	if _, sendCalls := backend.calls(); len(sendCalls) != 0 {
		t.Fatalf("an invalid target reached the backend: %+v", sendCalls)
	}
}

func TestServerMainGroupSendValidatesIDAndText(t *testing.T) {
	longID := strings.Repeat("a", 65)
	cases := []struct {
		name   string
		params map[string]any
	}{
		{"empty id", map[string]any{"project_id": "proj-1", "id": "", "text": "hi"}},
		{"blank id", map[string]any{"project_id": "proj-1", "id": "   ", "text": "hi"}},
		{"long id", map[string]any{"project_id": "proj-1", "id": longID, "text": "hi"}},
		{"unsafe id", map[string]any{"project_id": "proj-1", "id": "entry/1", "text": "hi"}},
		{"missing id", map[string]any{"project_id": "proj-1", "text": "hi"}},
		{"empty text", map[string]any{"project_id": "proj-1", "id": "entry-1", "text": ""}},
		{"blank text", map[string]any{"project_id": "proj-1", "id": "entry-1", "text": " \n "}},
		{"long text", map[string]any{"project_id": "proj-1", "id": "entry-1", "text": strings.Repeat("x", MaxMainGroupTextBytes+1)}},
		{"missing project", map[string]any{"id": "entry-1", "text": "hi"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := newMainGroupTestBackend()
			backend.setSend(MainGroupSendResult{Accepted: true}, nil)
			srv, device, certPEM := newTestServerWith(t, backend)
			client := dialTestClient(t, srv.Addr().String(), certPEM, device)

			resp := client.request(t, "main-group.send", tc.params)
			if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
				t.Fatalf("send = %+v, want bad_request", resp.Error)
			}
			if _, sendCalls := backend.calls(); len(sendCalls) != 0 {
				t.Fatalf("invalid request reached the backend: %+v", sendCalls)
			}
		})
	}
}

func TestServerMainGroupSendAcceptsTextAtTheBound(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.setSend(MainGroupSendResult{Accepted: true}, nil)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	text := strings.Repeat("x", MaxMainGroupTextBytes)
	resp := client.request(t, "main-group.send", map[string]any{"project_id": "proj-1", "id": "entry-1", "text": text})
	if !resp.OK {
		t.Fatalf("send at the bound failed: %+v", resp.Error)
	}
	_, sendCalls := backend.calls()
	if len(sendCalls) != 1 || sendCalls[0].params.Text != text {
		t.Fatalf("send calls = %+v", sendCalls)
	}
}

func TestServerMainGroupSendRetainsIDAcrossRetries(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.setSend(MainGroupSendResult{Accepted: true}, nil)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	const id = "retry-01"
	for i := 0; i < 2; i++ {
		resp := client.request(t, "main-group.send", map[string]any{"project_id": "proj-1", "id": id, "text": "重试"})
		if !resp.OK {
			t.Fatalf("attempt %d failed: %+v", i, resp.Error)
		}
	}
	_, sendCalls := backend.calls()
	if len(sendCalls) != 2 {
		t.Fatalf("send calls = %d, want 2", len(sendCalls))
	}
	if sendCalls[0].params.ID != id || sendCalls[1].params.ID != id {
		t.Fatalf("wire rewrote the retry id: %+v", sendCalls)
	}
}

func TestServerMainGroupSendStructuredRejection(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.setSend(MainGroupSendResult{
		Accepted: false,
		Error:    &MainGroupSendError{Code: "unknown_bot", Message: "没有这个 Bot"},
	}, nil)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "main-group.send", map[string]any{
		"id": "entry-1", "text": "hi", "project_id": "proj-1", "bot_id": "bot-x",
	})
	if !resp.OK {
		t.Fatalf("a refusal must be a result, not a transport error: %+v", resp.Error)
	}
	result := decodeMainGroupSend(t, resp.Result)
	if result.Accepted || result.Error == nil || result.Error.Code != "unknown_bot" || result.Error.Message != "没有这个 Bot" {
		t.Fatalf("result = %+v", result)
	}
}

func TestServerMainGroupSendRejectionAlwaysHasACode(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.setSend(MainGroupSendResult{Accepted: false}, nil)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "main-group.send", map[string]any{"project_id": "proj-1", "id": "entry-1", "text": "hi"})
	if !resp.OK {
		t.Fatalf("send failed: %+v", resp.Error)
	}
	result := decodeMainGroupSend(t, resp.Result)
	if result.Accepted || result.Error == nil || result.Error.Code != "rejected" {
		t.Fatalf("result = %+v, want a rejected error body", result)
	}
}

func TestServerMainGroupSendMapsBackendError(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.setSend(MainGroupSendResult{}, ErrUnknownProject)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "main-group.send", map[string]any{"project_id": "proj-1", "id": "entry-1", "text": "hi"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_project" {
		t.Fatalf("send = %+v, want unknown_project", resp.Error)
	}
}

func TestServerMainGroupSendUsesAuthenticatedDevice(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.setSend(MainGroupSendResult{Accepted: true}, nil)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "main-group.send", map[string]any{
		"project_id": "proj-1", "id": "entry-1", "text": "hi",
		"device_id": "somebody-else", "sender": "somebody-else",
	})
	if !resp.OK {
		t.Fatalf("send failed: %+v", resp.Error)
	}
	_, sendCalls := backend.calls()
	if len(sendCalls) != 1 {
		t.Fatalf("send calls = %+v", sendCalls)
	}
	if sendCalls[0].deviceID != device.ID {
		t.Fatalf("sender = %q, want the authenticated %q", sendCalls[0].deviceID, device.ID)
	}
}

func TestServerMainGroupSendMalformedParams(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.setSend(MainGroupSendResult{Accepted: true}, nil)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "main-group.send", map[string]any{"id": "entry-1", "text": 7})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("send = %+v, want bad_request", resp.Error)
	}
}

func TestServerMainGroupUnsupportedWithoutBackend(t *testing.T) {
	srv, device, certPEM := newTestServerWith(t, noMainGroupBackend{newFakeBackend()})
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "main-group.send", map[string]any{"id": "entry-1", "text": "hi"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("main-group.send = %+v, want unsupported", resp.Error)
	}
	// An unknown sub-method is still an unknown method, not an unsupported
	// feature: the dispatcher is additive.
	resp = client.request(t, "main-group.other", nil)
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" || resp.Error.Message != "unknown method" {
		t.Fatalf("main-group.other = %+v, want bad_request unknown method", resp.Error)
	}
}

func TestClientMainGroupMethods(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.setSnapshot(MainGroupSnapshotResult{
		WorkspaceID: "ws-1",
		Entries:     []MainGroupEntry{{ID: "entry-1", CreatedMS: 100, Kind: "user", Text: "hi"}},
		Members:     []MainGroupMember{{ProjectID: "proj-1", ProjectName: "jijm", BotID: "bot-1", Name: "小明"}},
	}, nil)
	backend.setSend(MainGroupSendResult{Accepted: true}, nil)
	srv, device, fingerprint := newClientTestServer(t, backend)
	client := dialClientForTest(t, clientTestConfig(srv, device, fingerprint))

	snapshot, err := client.MainGroupSnapshot(context.Background(), MainGroupSnapshotParams{ProjectID: "proj-1", Limit: 5})
	if err != nil {
		t.Fatalf("MainGroupSnapshot: %v", err)
	}
	if snapshot.WorkspaceID != "ws-1" || len(snapshot.Entries) != 1 || len(snapshot.Members) != 1 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	if _, err := client.MainGroupSnapshot(context.Background(), MainGroupSnapshotParams{ProjectID: "proj-1"}); err != nil {
		t.Fatalf("MainGroupSnapshot with empty page: %v", err)
	}
	send, err := client.MainGroupSend(context.Background(), MainGroupSendParams{
		ID: "entry-1", Text: "hi", ProjectID: "proj-1", BotID: "bot-1",
	})
	if err != nil {
		t.Fatalf("MainGroupSend: %v", err)
	}
	if !send.Accepted || send.Error != nil {
		t.Fatalf("send = %+v", send)
	}

	snapshotCalls, sendCalls := backend.calls()
	if len(snapshotCalls) != 2 || snapshotCalls[0] != (MainGroupSnapshotParams{ProjectID: "proj-1", Limit: 5}) ||
		snapshotCalls[1] != (MainGroupSnapshotParams{ProjectID: "proj-1", Limit: MainGroupEntriesMax}) {
		t.Fatalf("snapshot calls = %+v", snapshotCalls)
	}
	if len(sendCalls) != 1 || sendCalls[0].deviceID != device.ID {
		t.Fatalf("send calls = %+v", sendCalls)
	}

	backend.setSend(MainGroupSendResult{}, ErrUnknownProject)
	_, err = client.MainGroupSend(context.Background(), MainGroupSendParams{ProjectID: "proj-1", ID: "entry-2", Text: "hi"})
	var protocolErr *ProtocolError
	if !errors.As(err, &protocolErr) || protocolErr.Code != "unknown_project" {
		t.Fatalf("MainGroupSend error = %v, want unknown_project", err)
	}
}

func TestServerMainGroupRememberUsesAuthenticatedDevice(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.rememberRes = MainGroupRememberResult{Accepted: true}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "main-group.remember", map[string]any{
		"project_id": "proj-1", "id": "entry-1", "scope": "project", "device_id": "smuggled",
	})
	if !resp.OK {
		t.Fatalf("main-group.remember failed: %+v", resp.Error)
	}
	var result MainGroupRememberResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if !result.Accepted || result.Error != nil {
		t.Fatalf("remember result = %+v", result)
	}
	backend.mu.Lock()
	calls := append([]mainGroupRememberCall(nil), backend.rememberCalls...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0].deviceID != device.ID ||
		calls[0].params.ProjectID != "proj-1" || calls[0].params.ID != "entry-1" || calls[0].params.Scope != "project" {
		t.Fatalf("remember calls = %+v", calls)
	}

	// A refusal is a normal result, and an invalid scope never reaches the
	// backend.
	backend.mu.Lock()
	backend.rememberRes = MainGroupRememberResult{
		Error: &MainGroupSendError{Code: "invalid_scope", Message: "not allowed"},
	}
	backend.mu.Unlock()
	resp = client.request(t, "main-group.remember", map[string]any{"project_id": "proj-1", "id": "entry-1", "scope": "global"})
	if !resp.OK {
		t.Fatalf("structured refusal became a transport error: %+v", resp.Error)
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Accepted || result.Error == nil || result.Error.Code != "invalid_scope" {
		t.Fatalf("refusal = %+v", result)
	}
	bad := client.request(t, "main-group.remember", map[string]any{"project_id": "proj-1", "id": "entry-1", "scope": "  "})
	if bad.OK || bad.Error == nil || bad.Error.Code != "bad_request" {
		t.Fatalf("blank scope = %+v", bad.Error)
	}
}

func TestServerMainGroupRememberNoteUsesAuthenticatedDevice(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.noteRes = MainGroupRememberResult{Accepted: true}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	resp := client.request(t, "main-group.remember-note", map[string]any{
		"project_id": "proj-1", "id": "note-1", "text": "  keep releases in Chinese  ",
		"bot_id": "bot-1", "scope": "project", "device_id": "smuggled",
	})
	if !resp.OK {
		t.Fatalf("main-group.remember-note failed: %+v", resp.Error)
	}
	var result MainGroupRememberResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if !result.Accepted || result.Error != nil {
		t.Fatalf("remember-note result = %+v", result)
	}
	backend.mu.Lock()
	calls := append([]mainGroupRememberNoteCall(nil), backend.noteCalls...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0].deviceID != device.ID ||
		calls[0].params.ProjectID != "proj-1" || calls[0].params.ID != "note-1" ||
		calls[0].params.BotID != "bot-1" || calls[0].params.Scope != "project" ||
		calls[0].params.Text != "keep releases in Chinese" {
		t.Fatalf("remember-note calls = %+v", calls)
	}
	for _, params := range []map[string]any{
		{"project_id": "proj-1", "id": "note-1", "bot_id": "bot-1", "scope": "project"},
		{"project_id": "proj-1", "id": "note-1", "text": "x", "scope": "project"},
		{"project_id": "proj-1", "id": "note-1", "text": "x", "bot_id": "bot-1"},
	} {
		bad := client.request(t, "main-group.remember-note", params)
		if bad.OK || bad.Error == nil || bad.Error.Code != "bad_request" {
			t.Fatalf("invalid remember-note %+v = %+v", params, bad.Error)
		}
	}
}

func TestServerMainGroupRememberNoteUnsupportedWithoutInterface(t *testing.T) {
	srv, device, certPEM := newTestServerWith(t, noMainGroupBackend{newFakeBackend()})
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	resp := client.request(t, "main-group.remember-note", map[string]any{
		"project_id": "proj-1", "id": "note-1", "text": "x", "bot_id": "bot-1", "scope": "project",
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("main-group.remember-note = %+v, want unsupported", resp.Error)
	}
}

func TestServerMainGroupRememberUnsupportedWithoutInterface(t *testing.T) {
	srv, device, certPEM := newTestServerWith(t, noMainGroupBackend{newFakeBackend()})
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	resp := client.request(t, "main-group.remember", map[string]any{"id": "entry-1", "scope": "project"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("main-group.remember = %+v, want unsupported", resp.Error)
	}
}

func TestServerMainGroupSnapshotCarriesAdditiveState(t *testing.T) {
	backend := newMainGroupTestBackend()
	backend.setSnapshot(MainGroupSnapshotResult{
		Entries: []MainGroupEntry{{
			ID: "reply-1", CreatedMS: 100, Kind: "bot", Text: "done",
			ReplyTo: "entry-1", ChatTitle: "Work", Attempt: 2, Error: "",
			MemoryScope: "project", MemoryState: "committed",
			Associations: []MainGroupAssociation{{ChatID: "work-1", Title: "Work", Kind: "work"}},
		}},
	}, nil)
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	resp := client.request(t, "main-group.snapshot", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("snapshot failed: %+v", resp.Error)
	}
	got := decodeMainGroupSnapshot(t, resp.Result)
	if len(got.Entries) != 1 {
		t.Fatalf("entries = %+v", got.Entries)
	}
	entry := got.Entries[0]
	if entry.ReplyTo != "entry-1" || entry.ChatTitle != "Work" || entry.Attempt != 2 ||
		entry.MemoryScope != "project" || entry.MemoryState != "committed" ||
		len(entry.Associations) != 1 || entry.Associations[0].ChatID != "work-1" {
		t.Fatalf("additive fields lost: %+v", entry)
	}
}
