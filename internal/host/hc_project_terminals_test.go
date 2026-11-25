package host

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"jijm/internal/hc"
)

type fakeProjectTerminalsHC struct {
	mu       sync.Mutex
	runSpec  hc.RunSpec
	runAddr  string
	runErr   error
	readText string
	reads    []int
	sends    []fakeProjectTerminalSend
	keys     [][]string
}

type fakeProjectTerminalSend struct {
	address string
	text    string
	force   bool
}

func (f *fakeProjectTerminalsHC) Run(_ context.Context, spec hc.RunSpec) (hc.RunResult, error) {
	f.mu.Lock()
	f.runSpec = spec
	f.mu.Unlock()
	if f.runErr != nil {
		return hc.RunResult{}, f.runErr
	}
	return hc.RunResult{Terminal: hc.Terminal{Address: f.runAddr}}, nil
}

func (f *fakeProjectTerminalsHC) Read(_ context.Context, address string, lines int) (hc.ReadResult, error) {
	f.mu.Lock()
	f.reads = append(f.reads, lines)
	f.mu.Unlock()
	return hc.ReadResult{Text: f.readText}, nil
}

func (f *fakeProjectTerminalsHC) Send(_ context.Context, address, text string, force bool) (hc.SendResult, error) {
	f.mu.Lock()
	f.sends = append(f.sends, fakeProjectTerminalSend{address: address, text: text, force: force})
	f.mu.Unlock()
	return hc.SendResult{}, nil
}

func (f *fakeProjectTerminalsHC) Keys(_ context.Context, address string, keys ...string) (hc.KeysResult, error) {
	f.mu.Lock()
	f.keys = append(f.keys, append([]string(nil), keys...))
	f.mu.Unlock()
	return hc.KeysResult{}, nil
}

func (f *fakeProjectTerminalsHC) sent() []fakeProjectTerminalSend {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeProjectTerminalSend(nil), f.sends...)
}

type fakeProjectTerminalRows struct {
	rows       []ProjectTerminalRow
	added      []ProjectTerminalRow
	renamed    [][2]string
	closed     []string
	forgotten  []string
	listCalls  int
	byAddrCall int
}

func (f *fakeProjectTerminalRows) List() []ProjectTerminalRow {
	f.listCalls++
	return append([]ProjectTerminalRow(nil), f.rows...)
}

func (f *fakeProjectTerminalRows) ByAddress(address string) (ProjectTerminalRow, bool) {
	f.byAddrCall++
	for _, row := range f.rows {
		if row.Address == address {
			return row, true
		}
	}
	return ProjectTerminalRow{}, false
}

func (f *fakeProjectTerminalRows) Add(row ProjectTerminalRow) {
	f.added = append(f.added, row)
	f.rows = append(f.rows, row)
}

func (f *fakeProjectTerminalRows) Rename(address, name string) {
	f.renamed = append(f.renamed, [2]string{address, name})
	for i := range f.rows {
		if f.rows[i].Address == address {
			f.rows[i].Name = name
		}
	}
}

func (f *fakeProjectTerminalRows) Close(address string) bool {
	f.closed = append(f.closed, address)
	for i := range f.rows {
		if f.rows[i].Address == address {
			f.rows = append(f.rows[:i], f.rows[i+1:]...)
			return true
		}
	}
	return false
}

func (f *fakeProjectTerminalRows) Forget(address string) {
	f.forgotten = append(f.forgotten, address)
}

type fakeProjectTerminalState struct {
	byAddress map[string]hc.Terminal
	terms     []hc.Terminal
	lookups   int
	snapshots int
}

func (f *fakeProjectTerminalState) Terminal(address string) (hc.Terminal, bool) {
	f.lookups++
	term, ok := f.byAddress[address]
	return term, ok
}

func (f *fakeProjectTerminalState) Terminals() []hc.Terminal {
	f.snapshots++
	return append([]hc.Terminal(nil), f.terms...)
}

func projectTerminalTestLabels(project, name string) map[string]string {
	return map[string]string{
		defaultTerminalOwnedLabel:   "1",
		defaultTerminalProjectLabel: project,
		defaultTerminalNameLabel:    name,
	}
}

func newProjectTerminalTestAdapter(t *testing.T, cfg HCProjectTerminalsConfig) *HCProjectTerminals {
	t.Helper()
	if cfg.Labels == (ProjectTerminalLabels{}) {
		cfg.Labels = ProjectTerminalLabels{
			Owned:   defaultTerminalOwnedLabel,
			Shell:   defaultTerminalShellLabel,
			Name:    defaultTerminalNameLabel,
			Project: defaultTerminalProjectLabel,
			Preset:  defaultTerminalPresetLabel,
			HCName:  defaultTerminalHCNameLabel,
		}
	}
	return NewHCProjectTerminals(cfg)
}

func TestHCProjectTerminalsListRowsBeforeSnapshot(t *testing.T) {
	rows := &fakeProjectTerminalRows{rows: []ProjectTerminalRow{
		{Address: "r2", ProjectID: "p1", Name: "R2", Status: "exited"},
		{Address: "r1", ProjectID: "p1", Name: "R1", PresetID: "pre", Status: "running"},
	}}
	state := &fakeProjectTerminalState{
		byAddress: map[string]hc.Terminal{
			"r1": {Address: "r1", State: "blocked", Labels: map[string]string{defaultTerminalProjectLabel: "p1"}},
			"t9": {Address: "t9", State: "LIVE", Cwd: "/w", Labels: map[string]string{
				defaultTerminalOwnedLabel:   "1",
				defaultTerminalProjectLabel: "p1",
				defaultTerminalNameLabel:    "nine",
				defaultTerminalPresetLabel:  "p9",
			}},
		},
		terms: []hc.Terminal{
			{Address: "t9", State: "LIVE", Cwd: "/w", Labels: map[string]string{
				defaultTerminalOwnedLabel:   "1",
				defaultTerminalProjectLabel: "p1",
				defaultTerminalNameLabel:    "nine",
				defaultTerminalPresetLabel:  "p9",
			}},
			{Address: "t3", Labels: projectTerminalTestLabels("p2", "other")},
			{Address: "t4", Labels: map[string]string{defaultTerminalProjectLabel: "p1"}},
			{Address: "r1", State: "blocked", Labels: map[string]string{defaultTerminalProjectLabel: "p1"}},
		},
	}
	b := newProjectTerminalTestAdapter(t, HCProjectTerminalsConfig{
		Rows:      rows,
		State:     state,
		SavedName: func(address, label string) string { return "saved:" + label },
	})

	list, err := b.ListProjectTerminals(context.Background(), ProjectRef{ProjectID: "p1"})
	if err != nil {
		t.Fatal(err)
	}
	want := []ProjectTerminalInfo{
		{Address: "r2", ProjectID: "p1", Name: "R2", Status: "exited"},
		{Address: "r1", ProjectID: "p1", Name: "R1", PresetID: "pre", Status: "blocked"},
		{Address: "t9", ProjectID: "p1", Name: "saved:nine", PresetID: "p9", Status: "live", Cwd: "/w"},
	}
	if len(list) != len(want) {
		t.Fatalf("list = %+v, want %+v", list, want)
	}
	for i := range want {
		if list[i] != want[i] {
			t.Fatalf("list[%d] = %+v, want %+v", i, list[i], want[i])
		}
	}
}

func TestHCProjectTerminalsRejectsCrossProjectAddress(t *testing.T) {
	rows := &fakeProjectTerminalRows{rows: []ProjectTerminalRow{
		{Address: "r1", ProjectID: "p1", Name: "R1"},
	}}
	state := &fakeProjectTerminalState{
		byAddress: map[string]hc.Terminal{
			"t1": {Address: "t1", State: "live", Labels: projectTerminalTestLabels("p1", "one")},
		},
	}
	fakeHC := &fakeProjectTerminalsHC{readText: "secret"}
	b := newProjectTerminalTestAdapter(t, HCProjectTerminalsConfig{
		HC: func() ProjectTerminalsHC { return fakeHC }, Rows: rows, State: state,
	})
	ctx := context.Background()
	ref := ProjectRef{ProjectID: "p2"}

	if _, err := b.ReadProjectTerminal(ctx, ref, "t1", 0); !errors.Is(err, ErrUnknownProject) {
		t.Fatalf("read err = %v, want ErrUnknownProject", err)
	}
	if err := b.SendProjectTerminal(ctx, ref, ProjectTerminalSendReq{Address: "t1", Text: "x", Keys: []string{"enter"}}); !errors.Is(err, ErrUnknownProject) {
		t.Fatalf("send err = %v, want ErrUnknownProject", err)
	}
	if err := b.RenameProjectTerminal(ctx, ref, "t1", "x"); !errors.Is(err, ErrUnknownProject) {
		t.Fatalf("rename err = %v, want ErrUnknownProject", err)
	}
	if err := b.CloseProjectTerminal(ctx, ref, "t1"); !errors.Is(err, ErrUnknownProject) {
		t.Fatalf("close err = %v, want ErrUnknownProject", err)
	}
	if _, err := b.ReadProjectTerminal(ctx, ref, "r1", 0); !errors.Is(err, ErrUnknownProject) {
		t.Fatalf("row read err = %v, want ErrUnknownProject", err)
	}
	if len(fakeHC.reads) != 0 || len(fakeHC.sent()) != 0 || len(fakeHC.keys) != 0 {
		t.Fatalf("cross-project read reached hc: %+v %+v %+v", fakeHC.reads, fakeHC.sends, fakeHC.keys)
	}
	if len(rows.renamed) != 0 || len(rows.closed) != 0 || len(rows.forgotten) != 0 {
		t.Fatalf("cross-project call touched rows: %+v %+v %+v", rows.renamed, rows.closed, rows.forgotten)
	}
}

func TestHCProjectTerminalsRowFallback(t *testing.T) {
	rows := &fakeProjectTerminalRows{rows: []ProjectTerminalRow{
		{Address: "r1", ProjectID: "p1", Name: "R1", PresetID: "pre", Cwd: "/w"},
	}}
	fakeHC := &fakeProjectTerminalsHC{readText: "row output"}
	b := newProjectTerminalTestAdapter(t, HCProjectTerminalsConfig{
		HC: func() ProjectTerminalsHC { return fakeHC }, Rows: rows, State: &fakeProjectTerminalState{},
	})
	ctx := context.Background()
	ref := ProjectRef{ProjectID: "p1"}

	if _, err := b.ReadProjectTerminal(ctx, ref, "r1", 0); err != nil {
		t.Fatal(err)
	}
	if len(fakeHC.reads) != 1 || fakeHC.reads[0] != ProjectTerminalReadDefaultLines {
		t.Fatalf("read lines = %+v", fakeHC.reads)
	}
	if err := b.SendProjectTerminal(ctx, ref, ProjectTerminalSendReq{Address: "r1", Text: "y", Keys: []string{"enter"}}); err != nil {
		t.Fatal(err)
	}
	sent := fakeHC.sent()
	if len(sent) != 1 || sent[0] != (fakeProjectTerminalSend{address: "r1", text: "y", force: true}) {
		t.Fatalf("send = %+v", sent)
	}
	if len(fakeHC.keys) != 1 || len(fakeHC.keys[0]) != 1 || fakeHC.keys[0][0] != "enter" {
		t.Fatalf("keys = %+v", fakeHC.keys)
	}
	if err := b.RenameProjectTerminal(ctx, ref, "r1", "  renamed  "); err != nil {
		t.Fatal(err)
	}
	if len(rows.renamed) != 1 || rows.renamed[0] != [2]string{"r1", "renamed"} {
		t.Fatalf("renamed = %+v", rows.renamed)
	}
	if err := b.CloseProjectTerminal(ctx, ref, "r1"); err != nil {
		t.Fatal(err)
	}
	if len(rows.closed) != 1 || rows.closed[0] != "r1" {
		t.Fatalf("closed = %+v, forgot = %+v", rows.closed, rows.forgotten)
	}
}

func TestHCProjectTerminalsReadBounds(t *testing.T) {
	state := &fakeProjectTerminalState{
		byAddress: map[string]hc.Terminal{
			"t1": {Address: "t1", Labels: projectTerminalTestLabels("p1", "one")},
		},
	}
	fakeHC := &fakeProjectTerminalsHC{}
	b := newProjectTerminalTestAdapter(t, HCProjectTerminalsConfig{HC: func() ProjectTerminalsHC { return fakeHC }, State: state})
	ctx := context.Background()
	ref := ProjectRef{ProjectID: "p1"}

	if _, err := b.ReadProjectTerminal(ctx, ref, "t1", -1); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ReadProjectTerminal(ctx, ref, "t1", ProjectTerminalReadMaxLines+50); err != nil {
		t.Fatal(err)
	}
	if len(fakeHC.reads) != 2 || fakeHC.reads[0] != ProjectTerminalReadDefaultLines || fakeHC.reads[1] != ProjectTerminalReadMaxLines {
		t.Fatalf("read lines = %+v", fakeHC.reads)
	}

	fakeHC.readText = "€" + strings.Repeat("a", ProjectTerminalReadMaxBytes-2) + "z"
	res, err := b.ReadProjectTerminal(ctx, ref, "t1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || len(res.Text) > ProjectTerminalReadMaxBytes || !utf8.ValidString(res.Text) {
		t.Fatalf("truncated=%v bytes=%d valid=%v", res.Truncated, len(res.Text), utf8.ValidString(res.Text))
	}
	if strings.HasPrefix(res.Text, "\u20ac") {
		t.Fatalf("the cut kept a partial rune: %q", res.Text[:8])
	}
}

func TestHCProjectTerminalsCreateLaunchesPreset(t *testing.T) {
	rows := &fakeProjectTerminalRows{}
	fakeHC := &fakeProjectTerminalsHC{runAddr: "new1"}
	b := newProjectTerminalTestAdapter(t, HCProjectTerminalsConfig{
		HC:     func() ProjectTerminalsHC { return fakeHC },
		Rows:   rows,
		State:  &fakeProjectTerminalState{},
		Submit: func(fn func()) { fn() },
		Project: func(string) (ProjectTerminalProject, bool) {
			return ProjectTerminalProject{ID: "p1", On: "vps", Cwd: "/p"}, true
		},
		NextName:    func() string { return "终端 7" },
		NextHCName:  func() string { return "terminal-9" },
		LoginArgv:   func(on string) []string { return []string{"shell-" + on} },
		LaunchDelay: -1,
	})

	info, err := b.CreateProjectTerminal(context.Background(), ProjectRef{ProjectID: "p1"}, CreateProjectTerminalReq{
		Command:  "agy run",
		PresetID: " p-agy ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if info.Address != "new1" || info.ProjectID != "p1" || info.Name != "终端 7" || info.PresetID != "p-agy" || info.Status != "running" || info.Cwd != "/p" {
		t.Fatalf("info = %+v", info)
	}
	spec := fakeHC.runSpec
	if spec.Cwd != "/p" || spec.On != "vps" || spec.Name != "terminal-9" || !spec.NoParent {
		t.Fatalf("run spec = %+v", spec)
	}
	if len(spec.Argv) != 1 || spec.Argv[0] != "shell-vps" {
		t.Fatalf("argv = %+v", spec.Argv)
	}
	if spec.Labels[defaultTerminalOwnedLabel] != "1" || spec.Labels[defaultTerminalNameLabel] != "终端 7" ||
		spec.Labels[defaultTerminalHCNameLabel] != "terminal-9" || spec.Labels[defaultTerminalProjectLabel] != "p1" ||
		spec.Labels[defaultTerminalPresetLabel] != "p-agy" {
		t.Fatalf("labels = %+v", spec.Labels)
	}
	if len(rows.added) != 1 {
		t.Fatalf("added = %+v", rows.added)
	}
	row := rows.added[0]
	if row.Address != "new1" || row.ProjectID != "p1" || row.Name != "终端 7" || row.PresetID != "p-agy" ||
		row.HCName != "terminal-9" || row.On != "vps" || row.Cwd != "/p" {
		t.Fatalf("row = %+v", row)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		sent := fakeHC.sent()
		if len(sent) == 1 {
			if sent[0] != (fakeProjectTerminalSend{address: "new1", text: "agy run", force: true}) {
				t.Fatalf("launch = %+v", sent[0])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the preset launch command was not sent")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestHCProjectTerminalsCreateRequiresProject(t *testing.T) {
	fakeHC := &fakeProjectTerminalsHC{runAddr: "new1"}
	b := newProjectTerminalTestAdapter(t, HCProjectTerminalsConfig{
		HC:    func() ProjectTerminalsHC { return fakeHC },
		State: &fakeProjectTerminalState{},
	})
	if _, err := b.CreateProjectTerminal(context.Background(), ProjectRef{ProjectID: "p1"}, CreateProjectTerminalReq{Name: "x"}); !errors.Is(err, ErrUnknownProject) {
		t.Fatalf("err = %v, want ErrUnknownProject", err)
	}
	if fakeHC.runSpec.Name != "" || fakeHC.runSpec.Cwd != "" {
		t.Fatalf("unknown project ran a terminal: %+v", fakeHC.runSpec)
	}
}

func TestHCProjectTerminalsShutdown(t *testing.T) {
	submit := newQueuedSubmit()
	rows := &fakeProjectTerminalRows{rows: []ProjectTerminalRow{{Address: "r1", ProjectID: "p1"}}}
	state := &fakeProjectTerminalState{byAddress: map[string]hc.Terminal{
		"t1": {Address: "t1", Labels: projectTerminalTestLabels("p1", "one")},
	}}
	fakeHC := &fakeProjectTerminalsHC{runAddr: "new1"}
	b := newProjectTerminalTestAdapter(t, HCProjectTerminalsConfig{
		HC:       func() ProjectTerminalsHC { return fakeHC },
		Rows:     rows,
		State:    state,
		Submit:   submit.post,
		Stopping: func() bool { return true },
	})
	ctx := context.Background()
	ref := ProjectRef{ProjectID: "p1"}

	if _, err := b.ListProjectTerminals(ctx, ref); !errors.Is(err, ErrNotReady) {
		t.Fatalf("list err = %v, want ErrNotReady", err)
	}
	if _, err := b.CreateProjectTerminal(ctx, ref, CreateProjectTerminalReq{Name: "x"}); !errors.Is(err, ErrNotReady) {
		t.Fatalf("create err = %v, want ErrNotReady", err)
	}
	if _, err := b.ReadProjectTerminal(ctx, ref, "t1", 0); !errors.Is(err, ErrNotReady) {
		t.Fatalf("read err = %v, want ErrNotReady", err)
	}
	if err := b.SendProjectTerminal(ctx, ref, ProjectTerminalSendReq{Address: "t1", Text: "x"}); !errors.Is(err, ErrNotReady) {
		t.Fatalf("send err = %v, want ErrNotReady", err)
	}
	if err := b.RenameProjectTerminal(ctx, ref, "t1", "x"); !errors.Is(err, ErrNotReady) {
		t.Fatalf("rename err = %v, want ErrNotReady", err)
	}
	if err := b.CloseProjectTerminal(ctx, ref, "t1"); !errors.Is(err, ErrNotReady) {
		t.Fatalf("close err = %v, want ErrNotReady", err)
	}
	if submit.pending() != 0 || rows.listCalls != 0 || state.lookups != 0 || len(fakeHC.reads) != 0 || len(fakeHC.sent()) != 0 {
		t.Fatalf("shutdown touched work: submits=%d rows=%d state=%d", submit.pending(), rows.listCalls, state.lookups)
	}
}

func TestHCProjectTerminalsCanceledLookupSkipsState(t *testing.T) {
	submit := newQueuedSubmit()
	rows := &fakeProjectTerminalRows{rows: []ProjectTerminalRow{{Address: "r1", ProjectID: "p1"}}}
	b := newProjectTerminalTestAdapter(t, HCProjectTerminalsConfig{
		Rows:   rows,
		State:  &fakeProjectTerminalState{},
		Submit: submit.post,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := b.ListProjectTerminals(ctx, ProjectRef{ProjectID: "p1"})
		done <- err
	}()
	<-submit.ready
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled lookup did not return promptly")
	}
	if drained := submit.drain(); drained != 1 {
		t.Fatalf("drained %d callbacks, want 1", drained)
	}
	if rows.listCalls != 0 {
		t.Fatalf("canceled lookup read %d rows", rows.listCalls)
	}
}

func TestHCProjectTerminalsWithoutHCReturnsNotReady(t *testing.T) {
	rows := &fakeProjectTerminalRows{rows: []ProjectTerminalRow{{Address: "r1", ProjectID: "p1", Name: "R1"}}}
	b := newProjectTerminalTestAdapter(t, HCProjectTerminalsConfig{
		Rows:  rows,
		State: &fakeProjectTerminalState{},
	})
	ctx := context.Background()
	ref := ProjectRef{ProjectID: "p1"}
	if _, err := b.ReadProjectTerminal(ctx, ref, "r1", 0); !errors.Is(err, ErrNotReady) {
		t.Fatalf("read err = %v, want ErrNotReady", err)
	}
	if err := b.SendProjectTerminal(ctx, ref, ProjectTerminalSendReq{Address: "r1", Text: "x"}); !errors.Is(err, ErrNotReady) {
		t.Fatalf("send err = %v, want ErrNotReady", err)
	}
	if err := b.CloseProjectTerminal(ctx, ref, "r1"); !errors.Is(err, ErrNotReady) {
		t.Fatalf("close err = %v, want ErrNotReady", err)
	}
	if _, err := b.CreateProjectTerminal(ctx, ref, CreateProjectTerminalReq{Name: "x"}); !errors.Is(err, ErrNotReady) {
		t.Fatalf("create err = %v, want ErrNotReady", err)
	}
	if err := b.RenameProjectTerminal(ctx, ref, "r1", "renamed"); err != nil {
		t.Fatalf("rename without hc: %v", err)
	}
	if len(rows.renamed) != 1 {
		t.Fatalf("renamed = %+v", rows.renamed)
	}
}
