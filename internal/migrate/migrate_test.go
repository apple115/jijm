package migrate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"jijm/internal/doc"
)

// legacyFixture mirrors the two hc documents the desktop wrote before the
// local-first documents existed.
type legacyFixture struct {
	Projects []Project `json:"projects"`
	Chats    []Chat    `json:"chats"`
}

func fixtureInput(t *testing.T) Input {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "workspace.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var f legacyFixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	return Input{
		WorkspaceID:    "ws-fixture",
		DeviceID:       "1111111111111111",
		LegacyDeviceID: "2222222222222222",
		NowMS:          1762300000000,
		Projects:       f.Projects,
		Chats:          f.Chats,
		TranscriptPath: map[string]string{
			"c1": filepath.Join("testdata", "session.jsonl"),
		},
	}
}

func applyWorkspace(t *testing.T, ops []doc.Op) *doc.Workspace {
	t.Helper()
	ws := doc.NewWorkspace("ws-fixture", 0)
	for i, op := range ops {
		if err := ws.Apply(op); err != nil {
			t.Fatalf("apply workspace op %d (%s): %v", i, op.Type, err)
		}
	}
	return ws
}

func applyChat(t *testing.T, chatID string, ops []doc.Op) *doc.ChatDoc {
	t.Helper()
	c := doc.NewChatDoc(chatID)
	for i, op := range ops {
		if err := c.Apply(op); err != nil {
			t.Fatalf("apply chat op %d (%s): %v", i, op.Type, err)
		}
	}
	return c
}

// orderedItems mirrors the projection order Task 2 uses: HLC, then id. All
// migrated items come from one device, so the device tie-break is constant.
func orderedItems(t *testing.T, c *doc.ChatDoc) []*doc.Item {
	t.Helper()
	items := make([]*doc.Item, 0, len(c.Items))
	for _, it := range c.Items {
		items = append(items, it)
	}
	sort.Slice(items, func(i, j int) bool {
		if cmp := items[i].HLC.Compare(items[j].HLC); cmp != 0 {
			return cmp < 0
		}
		return items[i].ID < items[j].ID
	})
	return items
}

func fieldValue(t *testing.T, it *doc.Item, name string) any {
	t.Helper()
	f, ok := it.Fields[name]
	if !ok {
		t.Fatalf("item %s has no field %q (fields: %v)", it.ID, name, it.Fields)
	}
	return f.Value
}

func fieldString(t *testing.T, it *doc.Item, name string) string {
	t.Helper()
	v, ok := fieldValue(t, it, name).(string)
	if !ok {
		t.Fatalf("item %s field %q = %T, want string", it.ID, name, fieldValue(t, it, name))
	}
	return v
}

func fieldBool(t *testing.T, it *doc.Item, name string) bool {
	t.Helper()
	v, ok := fieldValue(t, it, name).(bool)
	if !ok {
		t.Fatalf("item %s field %q = %T, want bool", it.ID, name, fieldValue(t, it, name))
	}
	return v
}

func snapshot(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	return string(raw)
}

// sha16 is the item id rule: sha256 over NUL-separated parts, first 16 hex.
func sha16(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])[:16]
}

func testSha256Hex(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// testLineHash is the hash of one line as the no-uuid id rule sees it: the
// trimmed line, so a trailing newline cannot change the id.
func testLineHash(line string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(line)))
	return hex.EncodeToString(sum[:])
}

func isHex(s string, n int) bool {
	if len(s) != n || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func TestBuildLegacyFixture(t *testing.T) {
	in := fixtureInput(t)
	res, err := Build(in)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	if res.Stats.Projects != 2 || res.Stats.Chats != 2 || res.Stats.Items != 10 || res.Stats.Truncated != 0 {
		t.Fatalf("Stats = %+v, want projects 2, chats 2, items 10, truncated 0", res.Stats)
	}

	wantTypes := []string{"project.upsert", "project.upsert", "chat.upsert", "chat.session", "chat.upsert"}
	var types []string
	for i, op := range res.WorkspaceOps {
		types = append(types, op.Type)
		if op.Doc != "workspace" {
			t.Errorf("workspace op %d names document %q", i, op.Doc)
		}
		if op.Device != in.LegacyDeviceID {
			t.Errorf("workspace op %d device = %q, want %q", i, op.Device, in.LegacyDeviceID)
		}
		if op.Seq != uint64(i+1) {
			t.Errorf("workspace op %d seq = %d, want %d", i, op.Seq, i+1)
		}
		if op.V != doc.Schema {
			t.Errorf("workspace op %d version = %d, want %d", i, op.V, doc.Schema)
		}
	}
	if !reflect.DeepEqual(types, wantTypes) {
		t.Fatalf("workspace op types = %v, want %v", types, wantTypes)
	}

	ws := applyWorkspace(t, res.WorkspaceOps)

	p1 := ws.Projects["p1"]
	if p1 == nil {
		t.Fatal("project p1 missing")
	}
	if p1.Name != "jijm" || p1.Path != "/Users/apple115/Develop/jijm" || p1.CreatedAt != 1760000000*1000 {
		t.Errorf("project p1 = %+v", p1)
	}
	if p1.HostID != in.DeviceID {
		t.Errorf("local project host = %q, want device id %q", p1.HostID, in.DeviceID)
	}

	// Every migrated project is bound to this machine (spec 10.2), even a
	// project the legacy list named after another machine: a synthetic host id
	// would leave the chat unrunnable and unsyncable because no paired device
	// can ever match it. The machine name itself survives as the project's hc
	// machine, which the sidecar, Files and Git read.
	p2 := ws.Projects["p2"]
	if p2 == nil {
		t.Fatal("project p2 missing")
	}
	if p2.HostID != in.DeviceID {
		t.Errorf("remote project host = %q, want this machine %q", p2.HostID, in.DeviceID)
	}
	if p2.Machine != "studio" {
		t.Errorf("remote project machine = %q, want studio", p2.Machine)
	}
	if p1.Machine != "" {
		t.Errorf("local project machine = %q, want empty", p1.Machine)
	}
	if len(ws.Hosts) != 0 {
		t.Errorf("migration wrote host rows %v, want none: the local service owns the host list", ws.Hosts)
	}

	c1 := ws.Chats["c1"]
	if c1 == nil {
		t.Fatal("chat c1 missing")
	}
	if c1.Title != "Fix the parser" || c1.ProjectID != "p1" || c1.Model != "claude-opus-5-5" ||
		c1.Effort != "high" || c1.Mode != "dontAsk" {
		t.Errorf("chat c1 = %+v", c1)
	}
	if c1.SessionID != "sess-1" {
		t.Errorf("chat c1 session = %q, want sess-1", c1.SessionID)
	}
	if c1.CreatedAt != 1760000200*1000 || c1.UpdatedAt != 1760000300000 {
		t.Errorf("chat c1 times = created %d, updated %d", c1.CreatedAt, c1.UpdatedAt)
	}
	if c1.HostID != in.DeviceID {
		t.Errorf("chat c1 host = %q, want %q", c1.HostID, in.DeviceID)
	}

	c2 := ws.Chats["c2"]
	if c2 == nil {
		t.Fatal("chat c2 missing")
	}
	if c2.HostID != in.DeviceID {
		t.Errorf("chat c2 host = %q, want this machine %q", c2.HostID, in.DeviceID)
	}
	if c2.SessionID != "" {
		t.Errorf("chat c2 session = %q, want empty", c2.SessionID)
	}

	ops, ok := res.ChatOps["c1"]
	if !ok || len(ops) == 0 {
		t.Fatalf("chat c1 ops missing: %v", res.ChatOps)
	}
	if _, ok := res.ChatOps["c2"]; ok {
		t.Fatal("chat c2 has no transcript path but got chat ops")
	}
	for i, op := range ops {
		if op.Doc != "chat-c1" {
			t.Errorf("chat op %d names document %q", i, op.Doc)
		}
		if op.Device != in.LegacyDeviceID {
			t.Errorf("chat op %d device = %q, want %q", i, op.Device, in.LegacyDeviceID)
		}
		if op.Seq != uint64(i+1) {
			t.Errorf("chat op %d seq = %d, want %d", i, op.Seq, i+1)
		}
	}

	c := applyChat(t, "c1", ops)
	items := orderedItems(t, c)
	if len(items) != 10 {
		t.Fatalf("got %d items, want 10:\n%s", len(items), dumpItems(items))
	}

	wantKinds := []string{"user", "assistant", "tool", "user", "user", "notice", "tool", "tool", "assistant", "assistant"}
	wantTexts := []string{"hello", "running it", "", "", "what is this?", "command output", "", "", "no uuid", "done"}
	for i, it := range items {
		if it.Kind != wantKinds[i] {
			t.Errorf("item %d kind = %q, want %q", i, it.Kind, wantKinds[i])
		}
		if got := it.MaterializedText(); got != wantTexts[i] {
			t.Errorf("item %d text = %q, want %q", i, got, wantTexts[i])
		}
	}

	// The no-uuid line falls back to session, byte offset and line hash.
	raw, err := os.ReadFile(in.TranscriptPath["c1"])
	if err != nil {
		t.Fatalf("read transcript: %v", err)
	}
	var offset int64
	var noUUIDLine string
	for _, line := range strings.SplitAfter(string(raw), "\n") {
		if strings.Contains(line, `"no uuid"`) {
			noUUIDLine = line
			break
		}
		offset += int64(len(line))
	}
	if noUUIDLine == "" {
		t.Fatal("fixture has no no-uuid line")
	}
	fallbackID := sha16("sess-1", strconv.FormatInt(offset, 10), testLineHash(noUUIDLine), "0")

	wantIDs := []string{
		sha16("uuid", "u1", "0"),
		sha16("uuid", "a1", "0"),
		sha16("uuid", "a1", "1"),
		sha16("uuid", "u2", "0"),
		sha16("uuid", "u2", "1"),
		sha16("uuid", "s1", "0"),
		sha16("uuid", "a2", "0"),
		sha16("uuid", "a2", "1"),
		fallbackID,
		sha16("uuid", "a3", "0"),
	}
	seen := make(map[string]bool, len(items))
	for i, it := range items {
		if it.ID != wantIDs[i] {
			t.Errorf("item %d id = %q, want %q", i, it.ID, wantIDs[i])
		}
		if !isHex(it.ID, 16) {
			t.Errorf("item %d id %q is not 16 lowercase hex", i, it.ID)
		}
		if seen[it.ID] {
			t.Errorf("duplicate item id %q", it.ID)
		}
		seen[it.ID] = true
	}

	// Imported user history is authored by the chat's bound host, not the
	// migration's op author. On a local chat that is this device, so the
	// executor's "not my author" rule cannot mistake old history for a queued
	// remote message (spec 8.4/9).
	if items[0].Author != in.DeviceID || items[0].CreatedMS != time.Date(2026, 11, 4, 8, 22, 56, 87_000_000, time.UTC).UnixMilli() {
		t.Errorf("user row = %+v, want author %q", items[0], in.DeviceID)
	}
	// The text chunk keeps its migration-device key so a retried import of a
	// moved transcript window appends no second copy.
	if len(items[0].Text) != 1 || items[0].Text[0].Device != in.LegacyDeviceID || items[0].Text[0].Seq != 1 {
		t.Errorf("user text chunks = %+v, want device %q seq 1", items[0].Text, in.LegacyDeviceID)
	}

	bash := items[2]
	if bash.Author != in.DeviceID {
		t.Errorf("tool author = %q, want the chat host %q", bash.Author, in.DeviceID)
	}
	if got := fieldString(t, bash, "tool_name"); got != "Bash" {
		t.Errorf("tool_name = %q, want Bash", got)
	}
	if got := fieldString(t, bash, "tool_input"); got != `{"command":"ls"}` {
		t.Errorf("tool_input = %q", got)
	}
	if !fieldBool(t, bash, "tool_done") || !fieldBool(t, bash, "tool_ok") || fieldBool(t, bash, "tool_unknown") {
		t.Errorf("Bash result fields: done=%v ok=%v unknown=%v",
			fieldBool(t, bash, "tool_done"), fieldBool(t, bash, "tool_ok"), fieldBool(t, bash, "tool_unknown"))
	}
	if got := fieldString(t, bash, "tool_summary"); got != "file.txt" {
		t.Errorf("Bash tool_summary = %q, want file.txt", got)
	}

	read, grep := items[6], items[7]
	if fieldString(t, read, "tool_name") != "Read" || !fieldBool(t, read, "tool_done") || !fieldBool(t, read, "tool_ok") {
		t.Errorf("Read row did not pair with its result: %+v", read)
	}
	if got := fieldString(t, read, "tool_summary"); got != "read out" {
		t.Errorf("Read summary = %q", got)
	}
	if fieldString(t, grep, "tool_name") != "Grep" || !fieldBool(t, grep, "tool_done") || fieldBool(t, grep, "tool_ok") {
		t.Errorf("Grep row did not pair with its error result: %+v", grep)
	}
	if got := fieldString(t, grep, "tool_summary"); got != "grep out" {
		t.Errorf("Grep summary = %q", got)
	}

	image := items[3]
	if image.Kind != "user" || len(image.Blobs) != 1 {
		t.Fatalf("image row = %+v", image)
	}
	blob := image.Blobs[0]
	if blob.Name != "image" {
		t.Errorf("blob name = %q, want the placeholder name image", blob.Name)
	}
	if !isHex(blob.BlobID, 64) || blob.BlobID != testSha256Hex("blob", image.ID, "0") {
		t.Errorf("blob id = %q, want deterministic sha256 of the image row", blob.BlobID)
	}
	if blob.MediaType != "" {
		t.Errorf("blob media type = %q, want empty: the base64 payload must not be read", blob.MediaType)
	}

	notice := items[5]
	if notice.Kind != "notice" || notice.Author != in.DeviceID {
		t.Errorf("system row = %+v", notice)
	}
	if fieldBool(t, notice, "is_err") {
		t.Error("system notice should not be an error")
	}
}

func TestBuildIsIdempotent(t *testing.T) {
	in := fixtureInput(t)
	first, err := Build(in)
	if err != nil {
		t.Fatalf("first Build: %v", err)
	}
	second, err := Build(in)
	if err != nil {
		t.Fatalf("second Build: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatal("two builds of the same input differ")
	}

	ws := applyWorkspace(t, first.WorkspaceOps)
	want := snapshot(t, ws.Snapshot())
	for _, op := range second.WorkspaceOps {
		if err := ws.Apply(op); err != nil {
			t.Fatalf("re-apply workspace op: %v", err)
		}
	}
	if got := snapshot(t, ws.Snapshot()); got != want {
		t.Fatalf("applying the same workspace build twice changed state:\nbefore %s\nafter  %s", want, got)
	}
	if got := snapshot(t, applyWorkspace(t, second.WorkspaceOps).Snapshot()); got != want {
		t.Fatalf("second build materializes differently:\nwant %s\ngot  %s", want, got)
	}

	c := applyChat(t, "c1", first.ChatOps["c1"])
	wantChat := snapshot(t, c.Snapshot())
	for _, op := range second.ChatOps["c1"] {
		if err := c.Apply(op); err != nil {
			t.Fatalf("re-apply chat op: %v", err)
		}
	}
	if got := snapshot(t, c.Snapshot()); got != wantChat {
		t.Fatalf("applying the same chat build twice changed state:\nbefore %s\nafter  %s", wantChat, got)
	}
	if got := snapshot(t, applyChat(t, "c1", second.ChatOps["c1"]).Snapshot()); got != wantChat {
		t.Fatalf("second chat build materializes differently:\nwant %s\ngot  %s", wantChat, got)
	}
}

func TestBuildTailCap(t *testing.T) {
	if DefaultCapBytes != 256<<20 {
		t.Fatalf("DefaultCapBytes = %d, want 256 MiB", DefaultCapBytes)
	}

	dir := t.TempDir()
	oldLine := `{"type":"user","uuid":"old","message":{"role":"user","content":"old"}}` + "\n"
	cutLine := `{"type":"assistant","uuid":"cut","message":{"role":"assistant","content":[{"type":"text","text":"cut me"}]}}` + "\n"
	keptLine := `{"type":"assistant","uuid":"kept","message":{"role":"assistant","content":[{"type":"text","text":"kept"}]}}` + "\n"
	path := filepath.Join(dir, "session.jsonl")
	if err := os.WriteFile(path, []byte(oldLine+cutLine+keptLine), 0o600); err != nil {
		t.Fatal(err)
	}

	// The cut lands inside cutLine, so the importer must skip its fragment
	// and start on the kept line.
	capBytes := int64(len(cutLine)+len(keptLine)) - 7
	in := Input{
		WorkspaceID:    "w",
		DeviceID:       "dddddddddddddddd",
		LegacyDeviceID: "mmmmmmmmmmmmmmmm",
		NowMS:          1,
		Chats:          []Chat{{ID: "c", SessionID: "s", Created: 1}},
		TranscriptPath: map[string]string{"c": path},
		CapBytes:       capBytes,
	}
	res, err := Build(in)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if res.Stats.Truncated != 1 {
		t.Fatalf("Stats.Truncated = %d, want 1", res.Stats.Truncated)
	}
	items := orderedItems(t, applyChat(t, "c", res.ChatOps["c"]))
	if len(items) != 2 {
		t.Fatalf("got %d items, want a notice and the newest line:\n%s", len(items), dumpItems(items))
	}
	if items[0].Kind != "notice" || items[0].MaterializedText() != TruncatedNotice {
		t.Errorf("leading item = %q %q, want truncation notice %q", items[0].Kind, items[0].MaterializedText(), TruncatedNotice)
	}
	if got := items[1].MaterializedText(); got != "kept" {
		t.Errorf("newest item = %q, want kept", got)
	}
}

func TestBuildMissingTranscript(t *testing.T) {
	in := Input{
		WorkspaceID:    "w",
		DeviceID:       "dddddddddddddddd",
		LegacyDeviceID: "mmmmmmmmmmmmmmmm",
		NowMS:          1,
		Chats:          []Chat{{ID: "c", Title: "gone", Created: 1}},
		TranscriptPath: map[string]string{"c": filepath.Join(t.TempDir(), "missing.jsonl")},
	}
	res, err := Build(in)
	if err != nil {
		t.Fatalf("a missing transcript must not fail the build: %v", err)
	}
	if _, ok := res.ChatOps["c"]; ok {
		t.Fatalf("a missing transcript produced chat ops: %v", res.ChatOps["c"])
	}
	if res.Stats.Items != 0 {
		t.Fatalf("Stats.Items = %d, want 0", res.Stats.Items)
	}
}

// TestBuildSkipsUnreadableTranscript covers one chat whose transcript cannot
// be read (a directory here, a permission error in the field): it must not
// abort the import of every other chat.
func TestBuildSkipsUnreadableTranscript(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "good.jsonl")
	line := `{"type":"user","uuid":"u1","message":{"role":"user","content":"hello"}}`
	if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	in := Input{
		WorkspaceID:    "w",
		DeviceID:       "dddddddddddddddd",
		LegacyDeviceID: "mmmmmmmmmmmmmmmm",
		NowMS:          1,
		Chats: []Chat{
			{ID: "good", Created: 1},
			{ID: "bad", Created: 1},
		},
		TranscriptPath: map[string]string{
			"good": path,
			"bad":  t.TempDir(),
		},
	}
	res, err := Build(in)
	if err != nil {
		t.Fatalf("one unreadable transcript aborted the build: %v", err)
	}
	if res.Stats.Skipped != 1 {
		t.Fatalf("Stats.Skipped = %d, want 1", res.Stats.Skipped)
	}
	if len(res.ChatOps["good"]) == 0 {
		t.Fatal("the readable chat was not imported")
	}
	if _, ok := res.ChatOps["bad"]; ok {
		t.Fatalf("the unreadable chat produced ops: %v", res.ChatOps["bad"])
	}
}

func TestBuildSkipsMalformedLine(t *testing.T) {
	dir := t.TempDir()
	good := func(uuid, text string) string {
		return fmt.Sprintf(`{"type":"user","uuid":%q,"message":{"role":"user","content":%q}}`, uuid, text)
	}
	body := good("one", "one") + "\n" + `{"type":"assistant","uuid":` + "\n" + good("two", "two") + "\n"
	path := filepath.Join(dir, "session.jsonl")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	in := Input{
		WorkspaceID:    "w",
		DeviceID:       "dddddddddddddddd",
		LegacyDeviceID: "mmmmmmmmmmmmmmmm",
		NowMS:          1,
		Chats:          []Chat{{ID: "c", Created: 1}},
		TranscriptPath: map[string]string{"c": path},
	}
	res, err := Build(in)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	items := orderedItems(t, applyChat(t, "c", res.ChatOps["c"]))
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2:\n%s", len(items), dumpItems(items))
	}
	if items[0].MaterializedText() != "one" || items[1].MaterializedText() != "two" {
		t.Fatalf("malformed line was not skipped: %+v", items)
	}
}

// TestBuildBindsMachineProjectsToLocalDevice pins spec 10.2: a legacy project
// that named another machine, and every chat under it, is imported as this
// machine's work. The named machine has no paired host id on this device, and
// a synthetic one could neither run the chat nor receive its document.
func TestBuildBindsMachineProjectsToLocalDevice(t *testing.T) {
	in := Input{
		WorkspaceID:    "w",
		DeviceID:       "dddddddddddddddd",
		LegacyDeviceID: "mmmmmmmmmmmmmmmm",
		NowMS:          1,
		Projects: []Project{
			{ID: "local", Name: "local", Path: "/local", Created: 1},
			{ID: "remote", Name: "remote", Machine: "studio", Path: "/remote", Created: 1},
		},
		Chats: []Chat{
			{ID: "c-local", ProjectID: "local", Created: 2},
			{ID: "c-remote", ProjectID: "remote", Created: 3},
			{ID: "c-orphan", Created: 4},
		},
	}
	res, err := Build(in)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	ws := applyWorkspace(t, res.WorkspaceOps)
	for _, id := range []string{"local", "remote"} {
		if got := ws.Projects[id].HostID; got != in.DeviceID {
			t.Errorf("project %s host = %q, want this machine %q", id, got, in.DeviceID)
		}
	}
	for _, id := range []string{"c-local", "c-remote", "c-orphan"} {
		if got := ws.Chats[id].HostID; got != in.DeviceID {
			t.Errorf("chat %s host = %q, want this machine %q", id, got, in.DeviceID)
		}
	}
	for id := range ws.Hosts {
		t.Errorf("migration invented host row %q", id)
	}
}

// TestBuildProjectMachineOp pins the migrated project op: the machine name
// travels as its own field, while the host id stays this device (spec 10.2).
func TestBuildProjectMachineOp(t *testing.T) {
	in := Input{
		WorkspaceID:    "w",
		DeviceID:       "dddddddddddddddd",
		LegacyDeviceID: "mmmmmmmmmmmmmmmm",
		NowMS:          1,
		Projects: []Project{
			{ID: "remote", Name: "remote", Machine: "studio", Path: "/remote", Created: 1},
			{ID: "local", Name: "local", Path: "/local", Created: 2},
		},
	}
	res, err := Build(in)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(res.WorkspaceOps) != 2 {
		t.Fatalf("workspace ops = %d, want 2", len(res.WorkspaceOps))
	}
	var remote struct {
		HostID  string `json:"host_id"`
		Machine string `json:"machine"`
	}
	if err := json.Unmarshal(res.WorkspaceOps[0].Payload, &remote); err != nil {
		t.Fatalf("decode remote project op: %v", err)
	}
	if remote.Machine != "studio" || remote.HostID != in.DeviceID {
		t.Fatalf("remote project op = %+v, want machine studio and host %q", remote, in.DeviceID)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(res.WorkspaceOps[1].Payload, &raw); err != nil {
		t.Fatalf("decode local project op: %v", err)
	}
	if _, ok := raw["machine"]; ok {
		t.Fatalf("local project op carries a machine field: %s", res.WorkspaceOps[1].Payload)
	}
	ws := applyWorkspace(t, res.WorkspaceOps)
	if got := ws.Projects["remote"]; got == nil || got.Machine != "studio" || got.HostID != in.DeviceID {
		t.Fatalf("remote project projection = %+v, want machine studio and host %q", got, in.DeviceID)
	}
	if got := ws.Projects["local"]; got == nil || got.Machine != "" || got.HostID != in.DeviceID {
		t.Fatalf("local project projection = %+v, want no machine and host %q", got, in.DeviceID)
	}
}

func dumpItems(items []*doc.Item) string {
	var b strings.Builder
	for i, it := range items {
		fmt.Fprintf(&b, "  %d: id=%s kind=%s author=%s text=%q fields=%v\n",
			i, it.ID, it.Kind, it.Author, it.MaterializedText(), it.Fields)
	}
	return b.String()
}

func TestBuildImportsCompactionSummaryAsAssistantRow(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	const summary = "This session is being continued from a previous conversation that ran out of context.\n\nSummary:\n1. Primary Request and Intent"
	quoted, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"type":"user","uuid":"u1","timestamp":"2026-11-26T10:00:00Z","message":{"role":"user","content":"hello"}}`,
		`{"type":"user","uuid":"c1","timestamp":"2026-11-26T10:00:01Z","isCompactSummary":true,"message":{"role":"user","content":` + string(quoted) + `}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	in := Input{
		WorkspaceID:    "ws",
		DeviceID:       "1111111111111111",
		LegacyDeviceID: "2222222222222222",
		NowMS:          1762300000000,
		Chats:          []Chat{{ID: "c1", Title: "chat", Created: 1760000000}},
		TranscriptPath: map[string]string{"c1": path},
	}
	res, err := Build(in)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	chat := applyChat(t, "c1", res.ChatOps["c1"])
	kinds := map[string]string{}
	for _, item := range chat.Items {
		kinds[item.MaterializedText()] = item.Kind
	}
	if kinds["hello"] != "user" {
		t.Fatalf("person's row kind = %q, want user", kinds["hello"])
	}
	if kinds[summary] != "assistant" {
		t.Fatalf("compaction summary row kind = %q, want assistant", kinds[summary])
	}
}
