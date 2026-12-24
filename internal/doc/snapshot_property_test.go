package doc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"testing"

	moegojson "github.com/MoeForge/moego/json"
)

var snapPropDevices = []string{"dev-a", "dev-b", "dev-c"}

func snapPropStamp(r *rand.Rand) Stamp {
	return Stamp{
		HLC:    HLC{MS: int64(100 + r.Intn(5000)), Counter: uint32(r.Intn(4))},
		Device: snapPropDevices[r.Intn(len(snapPropDevices))],
	}
}

func snapPropPick(r *rand.Rand, values ...string) string {
	return values[r.Intn(len(values))]
}

func snapPropFields(r *rand.Rand, names ...string) map[string]Stamp {
	if r.Intn(7) == 0 {
		return nil
	}
	fields := make(map[string]Stamp)
	for _, name := range names {
		if r.Intn(2) == 0 {
			fields[name] = snapPropStamp(r)
		}
	}
	return fields
}

func snapPropSkills(r *rand.Rand) []string {
	if r.Intn(2) == 0 {
		return nil
	}
	out := make([]string, 1+r.Intn(3))
	for i := range out {
		out[i] = fmt.Sprintf("skill-%d", r.Intn(6))
	}
	return out
}

func snapPropBot(r *rand.Rand, projectID string, idx int) Bot {
	return Bot{
		ID:             fmt.Sprintf("%s-bot-%d", projectID, idx),
		ProjectID:      projectID,
		Name:           fmt.Sprintf("bot-%d", r.Intn(100)),
		Instructions:   snapPropPick(r, "", "be brief", "review code"),
		Model:          snapPropPick(r, "", "opus", "sonnet"),
		Effort:         snapPropPick(r, "", "low", "high"),
		MemoryScope:    snapPropPick(r, "", "project", "workspace"),
		ProactiveLevel: snapPropPick(r, "", "quiet", "active"),
		Skills:         snapPropSkills(r),
		Created:        int64(r.Intn(5000)),
	}
}

func snapPropProject(r *rand.Rand, id string, idx int) *Project {
	p := &Project{
		ID:        id,
		Name:      fmt.Sprintf("project-%d", idx),
		Machine:   snapPropPick(r, "", "studio", "laptop"),
		HostID:    snapPropPick(r, "host-1", "host-2", ""),
		Path:      snapPropPick(r, "/tmp/p", "", fmt.Sprintf("/Users/dev/p%d", idx)),
		CreatedAt: int64(r.Intn(5000)),
		Deleted:   r.Intn(5) == 0,
		BotHome:   r.Intn(2) == 0,
		Fields: snapPropFields(r, "name", "path", "host_id", "machine", "deleted",
			"created_at", "bots", "bot", "owner", "bot_home"),
	}
	if r.Intn(2) == 0 {
		p.Owner = &ProjectOwner{
			HomeID: snapPropPick(r, "", "home-a"),
			BotID:  snapPropPick(r, "", "bot-b"),
		}
	}
	if r.Intn(3) == 0 {
		p.Bots = make([]Bot, 1+r.Intn(2))
		for i := range p.Bots {
			p.Bots[i] = snapPropBot(r, id, i)
		}
	}
	if r.Intn(3) == 0 {
		bot := snapPropBot(r, id, 9)
		p.Bot = &bot
	}
	return p
}

func snapPropChat(r *rand.Rand, id, projectID string, idx int) *ChatMeta {
	return &ChatMeta{
		ID:           id,
		Title:        snapPropPick(r, "chat", "", fmt.Sprintf("chat %d", idx)),
		ProjectID:    projectID,
		RepoPath:     snapPropPick(r, "", "/repo/a", "/repo/b"),
		WorktreePath: snapPropPick(r, "", "/wt/a"),
		HostID:       snapPropPick(r, "host-1", "host-2", ""),
		Model:        snapPropPick(r, "opus", "sonnet", ""),
		Effort:       snapPropPick(r, "low", "high", ""),
		Mode:         snapPropPick(r, "normal", "plan", ""),
		Engine:       snapPropPick(r, "", "claude", "codex"),
		SessionID:    snapPropPick(r, "", fmt.Sprintf("sess-%d", idx)),
		CreatedAt:    int64(r.Intn(5000)),
		UpdatedAt:    int64(r.Intn(5000)),
		ArchivedAt:   []int64{0, 2500, 5000}[r.Intn(3)],
		AutoTitle:    r.Intn(2) == 0,
		TitleLocked:  r.Intn(2) == 0,
		Role:         snapPropPick(r, "", "worker"),
		BotID:        snapPropPick(r, "", "bot-1"),
		ParentChat:   snapPropPick(r, "", "c0"),
		Deleted:      r.Intn(5) == 0,
		Fields: snapPropFields(r, "title", "archived_at", "deleted", "session_id",
			"engine", "title_locked", "auto_title", "project_id", "host_id"),
	}
}

func snapPropHost(r *rand.Rand, id string) *Host {
	return &Host{
		ID:         id,
		Name:       snapPropPick(r, "host", ""),
		Kind:       snapPropPick(r, "mac", "linux", ""),
		LastSeenMS: int64(r.Intn(10000)),
		Fields:     snapPropFields(r, "name", "kind", "last_seen_ms"),
	}
}

func snapPropPreset(r *rand.Rand, id string, idx int) *TerminalPreset {
	p := &TerminalPreset{
		ID:        id,
		Name:      fmt.Sprintf("preset-%d", idx),
		Command:   snapPropPick(r, "ls", "zsh", ""),
		CreatedAt: int64(r.Intn(5000)),
		Deleted:   r.Intn(6) == 0,
		Fields:    snapPropFields(r, "name", "command", "host_commands", "deleted", "created_at"),
	}
	if r.Intn(2) == 0 {
		p.HostCommands = map[string]string{
			"host-1": snapPropPick(r, "", "cd /tmp && zsh"),
			"host-2": snapPropPick(r, "", "zsh -l"),
		}
	}
	return p
}

func snapPropMemory(r *rand.Rand, idx int) *BotMemoryRecord {
	rec := &BotMemoryRecord{
		Deleted: r.Intn(4) == 0,
		Stamp:   snapPropStamp(r),
	}
	switch r.Intn(3) {
	case 0:
		rec.Data = json.RawMessage(fmt.Sprintf(`{"note":"n%d","count":%d}`, idx, r.Intn(10)))
	case 1:
		rec.Data = json.RawMessage(fmt.Sprintf(`[%d,%d]`, idx, r.Intn(10)))
	}
	return rec
}

func snapPropRandomWorkspace(r *rand.Rand, idx int) *Workspace {
	w := NewWorkspace(fmt.Sprintf("ws-%d", idx), int64(1000+idx))
	var projects []string
	for i := 0; i < 1+r.Intn(4); i++ {
		id := fmt.Sprintf("p%d", i)
		w.Projects[id] = snapPropProject(r, id, idx*10+i)
		projects = append(projects, id)
	}
	for i := 0; i < 1+r.Intn(4); i++ {
		id := fmt.Sprintf("c%d", i)
		projectID := ""
		if r.Intn(4) != 0 {
			projectID = projects[r.Intn(len(projects))]
		}
		w.Chats[id] = snapPropChat(r, id, projectID, idx*10+i)
	}
	for i := 0; i < r.Intn(3); i++ {
		id := fmt.Sprintf("h%d", i)
		w.Hosts[id] = snapPropHost(r, id)
	}
	if r.Intn(5) == 0 {
		w.TerminalPresets = nil
	} else {
		for i := 0; i < 1+r.Intn(3); i++ {
			id := fmt.Sprintf("tp%d", i)
			w.TerminalPresets[id] = snapPropPreset(r, id, i)
		}
	}
	if r.Intn(5) == 0 {
		w.BotMemory = nil
	} else {
		for i := 0; i < 1+r.Intn(3); i++ {
			id := fmt.Sprintf("mem%d", i)
			w.BotMemory[id] = snapPropMemory(r, i)
		}
	}
	if r.Intn(5) == 0 {
		w.VV = nil
	} else {
		for _, device := range snapPropDevices {
			if r.Intn(3) != 0 {
				w.VV[device] = uint64(1 + r.Intn(20))
			}
		}
		if r.Intn(4) == 0 {
			w.VV["dev-zero"] = 0
		}
	}
	return w
}

func snapPropAssertRoundTrip(t *testing.T, label string, w *Workspace) {
	t.Helper()
	want := w.Snapshot()
	NormalizeWorkspace(&want)
	encoders := []struct {
		name    string
		marshal func(any) ([]byte, error)
	}{
		{name: "encoding/json", marshal: json.Marshal},
		{name: "moegojson", marshal: moegojson.Marshal},
	}
	for _, enc := range encoders {
		raw, err := enc.marshal(&want)
		if err != nil {
			t.Fatalf("%s: %s marshal snapshot: %v", label, enc.name, err)
		}
		var got Workspace
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("%s: %s unmarshal snapshot: %v\nraw: %s", label, enc.name, err, raw)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %s round trip mismatch\ngot:  %#v\nwant: %#v\nraw: %s", label, enc.name, got, want, raw)
		}
	}
}

func TestWorkspaceSnapshotRoundTripRandomizedProperty(t *testing.T) {
	r := rand.New(rand.NewSource(20261227))
	for i := 0; i < 200; i++ {
		w := snapPropRandomWorkspace(r, i)
		snapPropAssertRoundTrip(t, fmt.Sprintf("random-%d", i), w)
	}
}

func TestWorkspaceSnapshotRoundTripCornerCases(t *testing.T) {
	stamp := Stamp{HLC: HLC{MS: 500, Counter: 2}, Device: "dev-a"}
	other := Stamp{HLC: HLC{MS: 600, Counter: 1}, Device: "dev-b"}

	tombstoned := NewWorkspace("ws-tomb", 10)
	tombstoned.Projects["p1"] = &Project{
		ID: "p1", Name: "dead", HostID: "h1", Path: "/dead", CreatedAt: 11, Deleted: true,
		Fields: map[string]Stamp{"deleted": stamp, "name": other},
	}
	tombstoned.Chats["c1"] = &ChatMeta{
		ID: "c1", Title: "gone", ProjectID: "p1", HostID: "h1",
		CreatedAt: 12, UpdatedAt: 13, ArchivedAt: 14, Deleted: true,
		Fields: map[string]Stamp{"deleted": stamp, "title": other, "archived_at": stamp},
	}
	tombstoned.Chats["c2"] = &ChatMeta{
		ID: "c2", Title: "alive", HostID: "h1", AutoTitle: true, TitleLocked: true,
		Fields: map[string]Stamp{},
	}
	tombstoned.Hosts["h1"] = &Host{
		ID: "h1", Name: "mac", Kind: "darwin", LastSeenMS: 99,
		Fields: map[string]Stamp{"name": stamp},
	}
	tombstoned.TerminalPresets["tp1"] = &TerminalPreset{
		ID: "tp1", Name: "gone", Command: "ls", Deleted: true,
		Fields: map[string]Stamp{"deleted": stamp},
	}
	tombstoned.TerminalPresets["tp2"] = &TerminalPreset{
		ID: "tp2", Name: "live", Command: "zsh",
		HostCommands: map[string]string{"h1": "zsh"},
		Fields:       map[string]Stamp{"command": other},
	}
	tombstoned.BotMemory["m1"] = &BotMemoryRecord{Deleted: true, Stamp: stamp}
	tombstoned.BotMemory["m2"] = &BotMemoryRecord{Data: json.RawMessage(`{"k":"v"}`), Stamp: other}
	tombstoned.VV["dev-a"] = 2
	tombstoned.VV["dev-b"] = 1

	empty := NewWorkspace("ws-empty", 0)
	empty.Projects = nil
	empty.Chats = nil
	empty.Hosts = nil
	empty.TerminalPresets = nil
	empty.BotMemory = nil
	empty.VV = nil

	nilPointers := NewWorkspace("ws-nil", 5)
	nilPointers.Projects["p-nil"] = &Project{ID: "p-nil", Name: "bare", CreatedAt: 6, BotHome: true}
	nilPointers.Chats["c-zero"] = &ChatMeta{ID: "c-zero", ArchivedAt: 0}
	nilPointers.Hosts["h-zero"] = &Host{}
	nilPointers.TerminalPresets["tp-zero"] = &TerminalPreset{}
	nilPointers.BotMemory["m-zero"] = &BotMemoryRecord{Stamp: stamp}
	nilPointers.BotMemory["m-empty-json"] = &BotMemoryRecord{Data: json.RawMessage(`{}`), Stamp: other}
	nilPointers.VV["dev-a"] = 0

	restoredIDs := NewWorkspace("ws-ids", 7)
	restoredIDs.Projects["p-raw"] = &Project{Name: "raw", Path: "/raw", CreatedAt: 1}
	restoredIDs.Chats["c-raw"] = &ChatMeta{Title: "raw chat", HostID: "h-raw", CreatedAt: 2}
	restoredIDs.Hosts["h-raw"] = &Host{Name: "raw host", Kind: "linux"}
	restoredIDs.TerminalPresets["tp-raw"] = &TerminalPreset{Name: "raw preset", Command: "echo"}
	restoredIDs.BotMemory["m-raw"] = &BotMemoryRecord{Data: json.RawMessage(`[1,2,3]`), Stamp: stamp}

	cases := []struct {
		name string
		w    *Workspace
	}{
		{name: "tombstoned rows and stamps", w: tombstoned},
		{name: "empty maps and nil rows", w: empty},
		{name: "nil optional pointers and zero fields", w: nilPointers},
		{name: "row ids restored from map keys", w: restoredIDs},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snapPropAssertRoundTrip(t, tc.name, tc.w)
		})
	}
}

func snapPropCheckCodec(t *testing.T, label string, data []byte) {
	t.Helper()
	encoded, err := encodeSnapshot(data)
	if err != nil {
		t.Fatalf("%s: encodeSnapshot: %v", label, err)
	}
	if len(data) < snapshotCompressMin && !bytes.HasPrefix(data, []byte(snapshotMagic)) {
		if !bytes.Equal(encoded, data) {
			t.Fatalf("%s: short payload was transformed", label)
		}
	} else if !bytes.HasPrefix(encoded, []byte(snapshotMagic)) {
		t.Fatalf("%s: compressed payload lacks snapshot magic", label)
	}
	decoded, err := decodeSnapshot(encoded)
	if err != nil {
		t.Fatalf("%s: decodeSnapshot: %v", label, err)
	}
	if !bytes.Equal(decoded, data) {
		t.Fatalf("%s: round trip changed payload: got %d bytes, want %d", label, len(decoded), len(data))
	}
}

func TestSnapshotCodecRoundTripProperty(t *testing.T) {
	r := rand.New(rand.NewSource(20261228))
	pattern := []byte("jijm-snapshot-block-")
	sizes := []int{
		0, 1, 7,
		snapshotCompressMin - 1, snapshotCompressMin, snapshotCompressMin + 1,
		64 << 10, 96 << 10,
	}
	for _, size := range sizes {
		for _, kind := range []string{"zero", "random", "repetitive"} {
			var data []byte
			switch kind {
			case "zero":
				data = make([]byte, size)
			case "random":
				data = make([]byte, size)
				r.Read(data)
			case "repetitive":
				data = bytes.Repeat(pattern, size/len(pattern)+1)[:size]
			}
			snapPropCheckCodec(t, fmt.Sprintf("%s/%d", kind, size), data)
		}
	}
	for i := 0; i < 24; i++ {
		size := r.Intn(96 << 10)
		data := make([]byte, size)
		r.Read(data)
		snapPropCheckCodec(t, fmt.Sprintf("random-size/%d", size), data)
	}
	for _, data := range [][]byte{
		[]byte(snapshotMagic),
		append([]byte(snapshotMagic), []byte("hi")...),
		append([]byte(snapshotMagic), []byte("{}")...),
	} {
		snapPropCheckCodec(t, fmt.Sprintf("magic-prefix/%q", data), data)
	}
}

func TestSnapshotCodecRejectsMalformedCompressedPayload(t *testing.T) {
	big := make([]byte, 64<<10)
	for i := range big {
		big[i] = byte(i)
	}
	compressed, err := encodeSnapshot(big)
	if err != nil {
		t.Fatalf("encodeSnapshot: %v", err)
	}
	truncated := append([]byte(nil), compressed[:len(snapshotMagic)+6]...)
	cases := []struct {
		name string
		data []byte
	}{
		{name: "text after magic", data: append([]byte(snapshotMagic), []byte("not a zstd frame")...)},
		{name: "random bytes after magic", data: append([]byte(snapshotMagic), 0xde, 0xad, 0xbe, 0xef, 0x00, 0x01, 0x02)},
		{name: "truncated frame", data: truncated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if got := recover(); got != nil {
					t.Fatalf("decodeSnapshot panicked: %v", got)
				}
			}()
			decoded, err := decodeSnapshot(tc.data)
			if err == nil {
				t.Fatalf("decodeSnapshot accepted malformed payload and returned %d bytes", len(decoded))
			}
		})
	}
}

func snapPropNormalizeForCompare(w *Workspace) {
	for _, p := range w.Projects {
		if p == nil {
			continue
		}
		if len(p.Bots) == 0 {
			p.Bots = nil
		}
		for i := range p.Bots {
			if len(p.Bots[i].Skills) == 0 {
				p.Bots[i].Skills = nil
			}
		}
		if p.Bot != nil && len(p.Bot.Skills) == 0 {
			p.Bot.Skills = nil
		}
	}
	for _, tp := range w.TerminalPresets {
		if tp != nil && len(tp.HostCommands) == 0 {
			tp.HostCommands = nil
		}
	}
	for _, rec := range w.BotMemory {
		if rec == nil || len(rec.Data) == 0 {
			continue
		}
		rec.Data = snapPropCanonicalRaw(rec.Data)
	}
}

func snapPropCanonicalRaw(raw json.RawMessage) json.RawMessage {
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return append(json.RawMessage(nil), raw...)
	}
	var v any
	if err := json.Unmarshal(compact.Bytes(), &v); err != nil {
		return append(json.RawMessage(nil), compact.Bytes()...)
	}
	canon, err := json.Marshal(v)
	if err != nil {
		return append(json.RawMessage(nil), compact.Bytes()...)
	}
	return json.RawMessage(canon)
}

func FuzzWorkspaceSnapshotJSON(f *testing.F) {
	seed := NewWorkspace("ws-seed", 100)
	stamp := Stamp{HLC: HLC{MS: 400, Counter: 1}, Device: "dev-a"}
	seed.Projects["p1"] = &Project{
		ID: "p1", Name: "project", HostID: "h1", Path: "/tmp/p", CreatedAt: 10,
		Owner:  &ProjectOwner{HomeID: "home", BotID: "bot"},
		Bots:   []Bot{{ID: "b1", ProjectID: "p1", Name: "bot", Skills: []string{"git"}, Created: 11}},
		Fields: map[string]Stamp{"name": stamp, "owner": stamp},
	}
	seed.Chats["c1"] = &ChatMeta{
		ID: "c1", Title: "chat", ProjectID: "p1", HostID: "h1",
		Model: "opus", Effort: "high", Mode: "normal", SessionID: "sess-1",
		CreatedAt: 12, UpdatedAt: 13, ArchivedAt: 14, AutoTitle: true, TitleLocked: true,
		Deleted: true, Fields: map[string]Stamp{"deleted": stamp, "archived_at": stamp, "title": stamp},
	}
	seed.Hosts["h1"] = &Host{
		ID: "h1", Name: "mac", Kind: "darwin", LastSeenMS: 99,
		Fields: map[string]Stamp{"name": stamp},
	}
	seed.TerminalPresets["tp1"] = &TerminalPreset{
		ID: "tp1", Name: "preset", Command: "zsh",
		HostCommands: map[string]string{"h1": "cd /tmp"}, CreatedAt: 15,
		Fields: map[string]Stamp{"command": stamp},
	}
	seed.BotMemory["mem1"] = &BotMemoryRecord{Data: json.RawMessage(`{"note":"hello"}`), Stamp: stamp}
	seed.VV["dev-a"] = 3
	valid, err := json.Marshal(seed.Snapshot())
	if err != nil {
		f.Fatalf("marshal seed snapshot: %v", err)
	}
	f.Add(valid)
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"schema":1,"projects":{"p1":{"name":"gone","deleted":true,"fields":{"deleted":{"hlc":{"ms":400,"counter":1},"device":"dev-a"}}}},"chats":{"c1":{"title":"gone","deleted":true,"fields":{"deleted":{"hlc":{"ms":500},"device":"dev-b"}}}},"hosts":{},"vv":{"dev-a":2}}`))
	f.Add([]byte(`{"projects":{"p1":{"bots":[{"skills":[]}]}},"terminal_presets":{"tp":{"host_commands":{}}}}`))
	f.Add([]byte(`{"projects":{"p1":{"bots":[]}},"bot_memory":{"m":{"data": [1, 2, {"a" : 3}],"stamp":{"hlc":{"ms":1},"device":"d"}}}}`))
	f.Add([]byte(`{"projects":{"p1":null,"p2":{"name":"ok"}},"chats":null,"hosts":{},"vv":null}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`not json`))
	f.Add([]byte{0x00, 0xff, 0xfe, '{', '}'})

	f.Fuzz(func(t *testing.T, data []byte) {
		var w Workspace
		if err := json.Unmarshal(data, &w); err != nil {
			return
		}
		_ = w.PendingOps()
		snap := w.Snapshot()
		_ = snap.PendingOps()
		again, err := json.Marshal(&w)
		if err != nil {
			t.Fatalf("marshal decoded workspace: %v", err)
		}
		var w2 Workspace
		if err := json.Unmarshal(again, &w2); err != nil {
			t.Fatalf("re-unmarshal workspace snapshot: %v\njson: %s", err, again)
		}
		snapPropNormalizeForCompare(&w)
		snapPropNormalizeForCompare(&w2)
		if !reflect.DeepEqual(w, w2) {
			t.Fatalf("workspace snapshot re-decode changed the value\njson: %s\ngot:  %#v\nwant: %#v", again, w2, w)
		}
	})
}

func FuzzWorkspaceOpApply(f *testing.F) {
	opTypes := []string{
		"project.upsert",
		"project.delete",
		"chat.upsert",
		"chat.delete",
		"chat.session",
		"host.upsert",
		"terminal_preset.upsert",
		"terminal_preset.delete",
		"bot.memory",
		"unknown.op",
		"",
	}
	f.Add(uint8(0), []byte(`{"id":"p1","name":"project","path":"/tmp/p","host_id":"h1","created_at":1}`), "dev-a", uint64(1), int64(1000))
	f.Add(uint8(2), []byte(`{"id":"c1","title":"chat","host_id":"h1","session_id":"s1","archived_at":2500}`), "dev-b", uint64(1), int64(2000))
	f.Add(uint8(4), []byte(`{"id":"c1","session_id":"s2"}`), "dev-a", uint64(2), int64(2500))
	f.Add(uint8(3), []byte(`{"id":"c1"}`), "dev-a", uint64(3), int64(3000))
	f.Add(uint8(5), []byte(`{"id":"h1","name":"mac","kind":"darwin","last_seen_ms":99}`), "dev-a", uint64(1), int64(4000))
	f.Add(uint8(6), []byte(`{"id":"tp1","name":"preset","command":"zsh","host_commands":{"h1":"cd /tmp"}}`), "dev-a", uint64(1), int64(5000))
	f.Add(uint8(8), []byte(`{"id":"mem1","data":{"note":"hi"}}`), "dev-a", uint64(1), int64(6000))
	f.Add(uint8(9), []byte(`not json`), "dev-a", uint64(5), int64(7000))
	f.Add(uint8(10), []byte(`{}`), "", uint64(0), int64(0))

	f.Fuzz(func(t *testing.T, typeCode uint8, payload []byte, device string, seq uint64, ms int64) {
		typ := opTypes[int(typeCode)%len(opTypes)]
		op := Op{
			V: Schema, Doc: "workspace", Device: device, Seq: seq,
			HLC:  HLC{MS: ms, Counter: uint32(typeCode)},
			Type: typ, Payload: payload,
		}
		_ = ValidateWorkspaceOp(op)
		w := NewWorkspace("ws-op", 1)
		if err := w.Apply(op); err != nil {
			return
		}
		raw, err := json.Marshal(&w)
		if err != nil {
			t.Fatalf("marshal workspace after apply(%s): %v", typ, err)
		}
		var got Workspace
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("unmarshal workspace after apply(%s): %v\ndata: %s", typ, err, raw)
		}
	})
}
