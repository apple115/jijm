package doc

import (
	"math/rand"
	"reflect"
	"testing"
)

// Property tests for the chat-row merge in overlayChat (the merge behind
// Workspace.OverlayLocalState). merge(a, b) below means "import b into a
// copy of a": clone a, then overlayChat(dst=a-copy, src=b).
//
// Two validity preconditions on a pair of replicas are baked into the
// generator; both come from reading localFieldWins, not from wishing:
//
//   - A stamp identifies one write. Two replicas carrying the exact same
//     stamp for a field may differ only in the lossy-replica shape the
//     overlay is built for (equal stamp, one side's value dropped to the
//     zero value). Two different non-empty values under one stamp cannot
//     both be that write, and localFieldWins gives no order between them:
//     with equal stamps (or no stamps at all) and both values non-empty it
//     keeps the destination, so merge(a, b) and merge(b, a) disagree. That
//     dst-wins tie is pinned in
//     TestWorkspaceMergeCharacterizationAsymmetries and excluded here; the
//     archive law is stated under the same precondition ("same stamp, same
//     value").
//   - created_at is first-writer-wins on every path (apply and overlay):
//     both non-zero values are the one creation write, so they are equal
//     and carry its stamp; a zero side carries neither.
//
// Within those preconditions every value field commutes. The one exception
// is the stamp map's "deleted" entry: mergeTombstone returns early when the
// destination is already deleted, so when both sides are deleted with
// different stamps the merged row keeps the destination's stamp and
// merge(a, b) / merge(b, a) differ in Fields["deleted"] while agreeing on
// Deleted. That stamp is therefore extracted from the stamp-map
// commutativity assertion and pinned separately; the tombstone law itself
// (Deleted absorbing) is asserted unconditionally.

const mergePropertyCases = 2000

var mergeTestDevices = []string{"dev-a", "dev-b"}

// mergeChatPair merges b into a copy of a and returns the copy.
func mergeChatPair(a, b *ChatMeta) *ChatMeta {
	dst := cloneChatRow(a)
	overlayChat(dst, cloneChatRow(b))
	return dst
}

// --- generators -----------------------------------------------------------

type chatMergeGenerator struct {
	r *rand.Rand
}

func (g *chatMergeGenerator) stamp() Stamp {
	return Stamp{
		HLC:    HLC{MS: 100 + int64(g.r.Intn(3)), Counter: uint32(g.r.Intn(2))},
		Device: mergeTestDevices[g.r.Intn(len(mergeTestDevices))],
	}
}

// stampPair draws one stamp relationship: independent stamps, one shared
// stamp, one-sided stamps, or no stamps (a pre-stamp row).
func (g *chatMergeGenerator) stampPair() (a, b Stamp, aOK, bOK bool) {
	switch g.r.Intn(5) {
	case 0:
		return g.stamp(), g.stamp(), true, true
	case 1:
		s := g.stamp()
		return s, s, true, true
	case 2:
		return g.stamp(), Stamp{}, true, false
	case 3:
		return Stamp{}, g.stamp(), false, true
	default:
		return Stamp{}, Stamp{}, false, false
	}
}

// tieShape reports the stamp shapes where localFieldWins falls back to
// "non-empty beats empty, else destination wins": equal stamps or neither
// side stamped. Only there must the two values not be different non-empties.
func tieShape(a, b Stamp, aOK, bOK bool) bool {
	return (!aOK && !bOK) || (aOK && bOK && a == b)
}

func setMergeStamp(fields map[string]Stamp, name string, stamp Stamp, ok bool) {
	if ok {
		fields[name] = stamp
	}
}

func (g *chatMergeGenerator) stringField(values []string) (string, string, Stamp, Stamp, bool, bool) {
	aStamp, bStamp, aOK, bOK := g.stampPair()
	token := values[g.r.Intn(len(values))]
	aVal, bVal := values[g.r.Intn(len(values))], values[g.r.Intn(len(values))]
	if tieShape(aStamp, bStamp, aOK, bOK) {
		// Equal values, or the lossy shape (one side dropped to empty).
		switch g.r.Intn(4) {
		case 0:
			aVal, bVal = token, ""
		case 1:
			aVal, bVal = "", token
		case 2:
			aVal, bVal = token, token
		default:
			aVal, bVal = "", ""
		}
	}
	return aVal, bVal, aStamp, bStamp, aOK, bOK
}

func (g *chatMergeGenerator) intField(values []int64) (int64, int64, Stamp, Stamp, bool, bool) {
	aStamp, bStamp, aOK, bOK := g.stampPair()
	token := values[g.r.Intn(len(values))]
	aVal, bVal := values[g.r.Intn(len(values))], values[g.r.Intn(len(values))]
	if tieShape(aStamp, bStamp, aOK, bOK) {
		switch g.r.Intn(4) {
		case 0:
			aVal, bVal = token, 0
		case 1:
			aVal, bVal = 0, token
		case 2:
			aVal, bVal = token, token
		default:
			aVal, bVal = 0, 0
		}
	}
	return aVal, bVal, aStamp, bStamp, aOK, bOK
}

// boolField needs no tie constraint: for a bool the "empty" fallback picks
// true from either direction, so the result commutes unconditionally.
func (g *chatMergeGenerator) boolField() (bool, bool, Stamp, Stamp, bool, bool) {
	aStamp, bStamp, aOK, bOK := g.stampPair()
	return g.r.Intn(2) == 0, g.r.Intn(2) == 0, aStamp, bStamp, aOK, bOK
}

func (g *chatMergeGenerator) randomPair() (*ChatMeta, *ChatMeta) {
	a := &ChatMeta{ID: "c1", Fields: make(map[string]Stamp)}
	b := &ChatMeta{ID: "c1", Fields: make(map[string]Stamp)}

	var s1, s2 Stamp
	var ok1, ok2 bool
	a.Title, b.Title, s1, s2, ok1, ok2 = g.stringField([]string{"", "alpha", "beta"})
	setMergeStamp(a.Fields, "title", s1, ok1)
	setMergeStamp(b.Fields, "title", s2, ok2)
	a.HostID, b.HostID, s1, s2, ok1, ok2 = g.stringField([]string{"", "host-a", "host-b"})
	setMergeStamp(a.Fields, "host_id", s1, ok1)
	setMergeStamp(b.Fields, "host_id", s2, ok2)
	a.ProjectID, b.ProjectID, s1, s2, ok1, ok2 = g.stringField([]string{"", "proj-a", "proj-b"})
	setMergeStamp(a.Fields, "project_id", s1, ok1)
	setMergeStamp(b.Fields, "project_id", s2, ok2)
	a.RepoPath, b.RepoPath, s1, s2, ok1, ok2 = g.stringField([]string{"", "/repo-a", "/repo-b"})
	setMergeStamp(a.Fields, "repo_path", s1, ok1)
	setMergeStamp(b.Fields, "repo_path", s2, ok2)
	a.WorktreePath, b.WorktreePath, s1, s2, ok1, ok2 = g.stringField([]string{"", "/wt-a", "/wt-b"})
	setMergeStamp(a.Fields, "worktree_path", s1, ok1)
	setMergeStamp(b.Fields, "worktree_path", s2, ok2)
	a.Model, b.Model, s1, s2, ok1, ok2 = g.stringField([]string{"", "model-a", "model-b"})
	setMergeStamp(a.Fields, "model", s1, ok1)
	setMergeStamp(b.Fields, "model", s2, ok2)
	a.Effort, b.Effort, s1, s2, ok1, ok2 = g.stringField([]string{"", "low", "high"})
	setMergeStamp(a.Fields, "effort", s1, ok1)
	setMergeStamp(b.Fields, "effort", s2, ok2)
	a.Mode, b.Mode, s1, s2, ok1, ok2 = g.stringField([]string{"", "chat", "work"})
	setMergeStamp(a.Fields, "mode", s1, ok1)
	setMergeStamp(b.Fields, "mode", s2, ok2)
	a.Engine, b.Engine, s1, s2, ok1, ok2 = g.stringField([]string{"", "agy", "claude"})
	setMergeStamp(a.Fields, "engine", s1, ok1)
	setMergeStamp(b.Fields, "engine", s2, ok2)
	a.Role, b.Role, s1, s2, ok1, ok2 = g.stringField([]string{"", "user", "bot"})
	setMergeStamp(a.Fields, "role", s1, ok1)
	setMergeStamp(b.Fields, "role", s2, ok2)
	a.BotID, b.BotID, s1, s2, ok1, ok2 = g.stringField([]string{"", "bot-1", "bot-2"})
	setMergeStamp(a.Fields, "bot_id", s1, ok1)
	setMergeStamp(b.Fields, "bot_id", s2, ok2)
	a.ParentChat, b.ParentChat, s1, s2, ok1, ok2 = g.stringField([]string{"", "parent-a", "parent-b"})
	setMergeStamp(a.Fields, "parent_chat", s1, ok1)
	setMergeStamp(b.Fields, "parent_chat", s2, ok2)
	a.SessionID, b.SessionID, s1, s2, ok1, ok2 = g.stringField([]string{"", "sess-a", "sess-b"})
	setMergeStamp(a.Fields, "session_id", s1, ok1)
	setMergeStamp(b.Fields, "session_id", s2, ok2)

	a.UpdatedAt, b.UpdatedAt, s1, s2, ok1, ok2 = g.intField([]int64{0, 1000, 2000})
	setMergeStamp(a.Fields, "updated_at", s1, ok1)
	setMergeStamp(b.Fields, "updated_at", s2, ok2)
	a.ArchivedAt, b.ArchivedAt, s1, s2, ok1, ok2 = g.intField([]int64{0, 2500, 5000})
	setMergeStamp(a.Fields, "archived_at", s1, ok1)
	setMergeStamp(b.Fields, "archived_at", s2, ok2)

	a.AutoTitle, b.AutoTitle, s1, s2, ok1, ok2 = g.boolField()
	setMergeStamp(a.Fields, "auto_title", s1, ok1)
	setMergeStamp(b.Fields, "auto_title", s2, ok2)
	a.TitleLocked, b.TitleLocked, s1, s2, ok1, ok2 = g.boolField()
	setMergeStamp(a.Fields, "title_locked", s1, ok1)
	setMergeStamp(b.Fields, "title_locked", s2, ok2)

	// created_at: one creation write, either carried by both sides or
	// dropped to zero on one side (see the precondition note above).
	createdAt := []int64{0, 1000, 2000}[g.r.Intn(3)]
	createdStamp := g.stamp()
	a.CreatedAt, b.CreatedAt = createdAt, createdAt
	if g.r.Intn(3) == 0 {
		a.CreatedAt = 0
	}
	if g.r.Intn(3) == 0 {
		b.CreatedAt = 0
	}
	if a.CreatedAt != 0 {
		a.Fields["created_at"] = createdStamp
	}
	if b.CreatedAt != 0 {
		b.Fields["created_at"] = createdStamp
	}

	// deleted: an independent tombstone per side, stamped when set.
	a.Deleted = g.r.Intn(4) == 0
	if a.Deleted {
		a.Fields["deleted"] = g.stamp()
	}
	b.Deleted = g.r.Intn(4) == 0
	if b.Deleted {
		b.Fields["deleted"] = g.stamp()
	}

	return a, b
}

// --- law assertions -------------------------------------------------------

func requireTombstoneAbsorbing(t *testing.T, a, b *ChatMeta) {
	t.Helper()
	want := a.Deleted || b.Deleted
	if got := mergeChatPair(a, b); got.Deleted != want {
		t.Fatalf("merge(a,b).Deleted = %v, want %v (a.Deleted=%v b.Deleted=%v)\na=%+v\nb=%+v",
			got.Deleted, want, a.Deleted, b.Deleted, a, b)
	}
	if got := mergeChatPair(b, a); got.Deleted != want {
		t.Fatalf("merge(b,a).Deleted = %v, want %v (a.Deleted=%v b.Deleted=%v)\na=%+v\nb=%+v",
			got.Deleted, want, a.Deleted, b.Deleted, a, b)
	}
}

// expectedArchived is the ArchiveLWW winner for a valid pair: the larger
// stamp's value, the only stamp when one side is unstamped, and in a tie
// (equal stamps or neither stamped) the non-zero value — never a flip
// between two different non-zero values, which the precondition excludes.
func expectedArchived(a, b *ChatMeta) (int64, Stamp, bool) {
	aStamp, aOK := a.Fields["archived_at"]
	bStamp, bOK := b.Fields["archived_at"]
	switch {
	case aOK && bOK:
		switch {
		case aStamp.After(bStamp):
			return a.ArchivedAt, aStamp, true
		case bStamp.After(aStamp):
			return b.ArchivedAt, bStamp, true
		case a.ArchivedAt != 0:
			return a.ArchivedAt, aStamp, true
		default:
			return b.ArchivedAt, bStamp, true
		}
	case aOK:
		return a.ArchivedAt, aStamp, true
	case bOK:
		return b.ArchivedAt, bStamp, true
	default:
		if a.ArchivedAt != 0 {
			return a.ArchivedAt, Stamp{}, false
		}
		return b.ArchivedAt, Stamp{}, false
	}
}

func requireArchiveLWW(t *testing.T, a, b *ChatMeta) {
	t.Helper()
	wantValue, wantStamp, wantStampOK := expectedArchived(a, b)
	ab, ba := mergeChatPair(a, b), mergeChatPair(b, a)
	_, aStampOK := a.Fields["archived_at"]
	_, bStampOK := b.Fields["archived_at"]
	if ab.ArchivedAt != wantValue || ba.ArchivedAt != wantValue {
		t.Fatalf("archived_at = %d / %d, want LWW winner %d (a=%d@%+v/%v b=%d@%+v/%v)",
			ab.ArchivedAt, ba.ArchivedAt, wantValue,
			a.ArchivedAt, a.Fields["archived_at"], aStampOK,
			b.ArchivedAt, b.Fields["archived_at"], bStampOK)
	}
	if ab.ArchivedAt != ba.ArchivedAt {
		t.Fatalf("archived_at does not commute: merge(a,b)=%d merge(b,a)=%d\na=%+v\nb=%+v",
			ab.ArchivedAt, ba.ArchivedAt, a, b)
	}
	abStamp, abOK := ab.Fields["archived_at"]
	baStamp, baOK := ba.Fields["archived_at"]
	if abOK != wantStampOK || baOK != wantStampOK || (wantStampOK && (abStamp != wantStamp || baStamp != wantStamp)) {
		t.Fatalf("archived_at stamp = %+v/%v and %+v/%v, want %+v/%v\na=%+v\nb=%+v",
			abStamp, abOK, baStamp, baOK, wantStamp, wantStampOK, a, b)
	}
}

func chatValuesEqual(a, b *ChatMeta) bool {
	ac, bc := *a, *b
	ac.Fields, bc.Fields = nil, nil
	return reflect.DeepEqual(ac, bc)
}

func stampsEqualExcept(a, b map[string]Stamp, skip string) bool {
	keys := make(map[string]bool, len(a)+len(b))
	for name := range a {
		keys[name] = true
	}
	for name := range b {
		keys[name] = true
	}
	for name := range keys {
		if name == skip {
			continue
		}
		if a[name] != b[name] {
			return false
		}
	}
	return true
}

func requireMergeIdempotent(t *testing.T, x *ChatMeta) {
	t.Helper()
	got := mergeChatPair(x, x)
	if !chatValuesEqual(got, x) {
		t.Fatalf("merge(x,x) values = %+v, want x = %+v", got, x)
	}
	if !stampsEqualExcept(got.Fields, x.Fields, "") {
		t.Fatalf("merge(x,x) stamps = %+v, want x stamps = %+v", got.Fields, x.Fields)
	}
}

func requireMergeCommutative(t *testing.T, a, b *ChatMeta) {
	t.Helper()
	ab, ba := mergeChatPair(a, b), mergeChatPair(b, a)
	if !chatValuesEqual(ab, ba) {
		t.Fatalf("merge(a,b) and merge(b,a) values differ:\nmerge(a,b)=%+v\nmerge(b,a)=%+v\na=%+v\nb=%+v", ab, ba, a, b)
	}
	// Fields["deleted"] is the one extracted stamp (see the file note).
	if !stampsEqualExcept(ab.Fields, ba.Fields, "deleted") {
		t.Fatalf("merge(a,b) and merge(b,a) stamps differ (outside deleted):\n%+v\n%+v\na=%+v\nb=%+v", ab.Fields, ba.Fields, a, b)
	}
}

// --- property 1: tombstone absorbing --------------------------------------

func TestWorkspaceMergeTombstoneAbsorbing(t *testing.T) {
	g := &chatMergeGenerator{r: rand.New(rand.NewSource(20240521))}
	for i := 0; i < mergePropertyCases; i++ {
		a, b := g.randomPair()
		requireTombstoneAbsorbing(t, a, b)
	}

	for _, tc := range []struct {
		name          string
		aDeleted      bool
		bDeleted      bool
		aArchivedAt   int64
		bArchivedAt   int64
		deletedStamps bool
	}{
		{name: "neither deleted", aArchivedAt: 2500, bArchivedAt: 5000},
		{name: "only a deleted", aDeleted: true, aArchivedAt: 2500, bArchivedAt: 5000, deletedStamps: true},
		{name: "only b deleted", bDeleted: true, aArchivedAt: 5000, bArchivedAt: 2500, deletedStamps: true},
		{name: "both deleted", aDeleted: true, bDeleted: true, aArchivedAt: 2500, bArchivedAt: 2500, deletedStamps: true},
		{name: "a deleted without stamp", aDeleted: true},
		{name: "b deleted without stamp", bDeleted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := boundaryChat(tc.aArchivedAt, tc.aDeleted, nil)
			b := boundaryChat(tc.bArchivedAt, tc.bDeleted, nil)
			if tc.deletedStamps {
				if tc.aDeleted {
					a.Fields["deleted"] = Stamp{HLC: HLC{MS: 100}, Device: "dev-a"}
				}
				if tc.bDeleted {
					b.Fields["deleted"] = Stamp{HLC: HLC{MS: 200}, Device: "dev-b"}
				}
			}
			requireTombstoneAbsorbing(t, a, b)
		})
	}
}

// boundaryChat is a minimal row for the boundary tables: the fields the
// case does not name are held equal on both sides.
func boundaryChat(archivedAt int64, deleted bool, stamps map[string]Stamp) *ChatMeta {
	fields := make(map[string]Stamp, len(stamps))
	for name, stamp := range stamps {
		fields[name] = stamp
	}
	return &ChatMeta{
		ID:         "c1",
		Title:      "chat",
		HostID:     "host-a",
		ProjectID:  "proj-a",
		ArchivedAt: archivedAt,
		Deleted:    deleted,
		CreatedAt:  1000,
		Fields:     fields,
	}
}

// --- property 2: archive LWW ----------------------------------------------

func TestWorkspaceMergeArchiveLWW(t *testing.T) {
	g := &chatMergeGenerator{r: rand.New(rand.NewSource(20240522))}
	for i := 0; i < mergePropertyCases; i++ {
		a, b := g.randomPair()
		requireArchiveLWW(t, a, b)
	}

	stamp := func(ms int64, counter uint32, device string) Stamp {
		return Stamp{HLC: HLC{MS: ms, Counter: counter}, Device: device}
	}
	s100a := stamp(100, 0, "dev-a")
	s100b := stamp(100, 0, "dev-b")
	s200a := stamp(200, 0, "dev-a")
	s100c1 := stamp(100, 1, "dev-a")

	for _, tc := range []struct {
		name      string
		aArchived int64
		bArchived int64
		aStamp    Stamp
		bStamp    Stamp
		aStampOK  bool
		bStampOK  bool
		want      int64
	}{
		{name: "newer b archives", aArchived: 2500, bArchived: 5000, aStamp: s100a, bStamp: s200a, aStampOK: true, bStampOK: true, want: 5000},
		{name: "newer a archives", aArchived: 5000, bArchived: 2500, aStamp: s200a, bStamp: s100a, aStampOK: true, bStampOK: true, want: 5000},
		{name: "newer b clears", aArchived: 5000, bArchived: 0, aStamp: s100a, bStamp: s200a, aStampOK: true, bStampOK: true, want: 0},
		{name: "newer a clears", aArchived: 0, bArchived: 5000, aStamp: s200a, bStamp: s100a, aStampOK: true, bStampOK: true, want: 0},
		{name: "same stamp same value", aArchived: 5000, bArchived: 5000, aStamp: s100a, bStamp: s100a, aStampOK: true, bStampOK: true, want: 5000},
		{name: "same stamp a dropped value", aArchived: 0, bArchived: 5000, aStamp: s100a, bStamp: s100a, aStampOK: true, bStampOK: true, want: 5000},
		{name: "same stamp b dropped value", aArchived: 5000, bArchived: 0, aStamp: s100a, bStamp: s100a, aStampOK: true, bStampOK: true, want: 5000},
		{name: "same stamp both zero", aArchived: 0, bArchived: 0, aStamp: s100a, bStamp: s100a, aStampOK: true, bStampOK: true, want: 0},
		{name: "only a stamped clear beats unstamped value", aArchived: 0, bArchived: 5000, aStamp: s100a, aStampOK: true, want: 0},
		{name: "only b stamped archive beats unstamped zero", aArchived: 0, bArchived: 5000, bStamp: s100a, bStampOK: true, want: 5000},
		{name: "only a stamped archive", aArchived: 5000, bArchived: 0, aStamp: s100a, aStampOK: true, want: 5000},
		{name: "neither stamped one zero", aArchived: 0, bArchived: 5000, want: 5000},
		{name: "neither stamped equal", aArchived: 2500, bArchived: 2500, want: 2500},
		{name: "neither stamped both zero", aArchived: 0, bArchived: 0, want: 0},
		{name: "device breaks HLC tie", aArchived: 2500, bArchived: 5000, aStamp: s100a, bStamp: s100b, aStampOK: true, bStampOK: true, want: 5000},
		{name: "counter breaks MS tie", aArchived: 5000, bArchived: 2500, aStamp: s100c1, bStamp: s100a, aStampOK: true, bStampOK: true, want: 5000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stampsFor := func(stamp Stamp, ok bool, deleted bool) map[string]Stamp {
				m := make(map[string]Stamp)
				if ok {
					m["archived_at"] = stamp
				}
				if deleted {
					m["deleted"] = stamp
				}
				return m
			}
			a := boundaryChat(tc.aArchived, false, stampsFor(tc.aStamp, tc.aStampOK, false))
			b := boundaryChat(tc.bArchived, false, stampsFor(tc.bStamp, tc.bStampOK, false))
			if got := mergeChatPair(a, b).ArchivedAt; got != tc.want {
				t.Fatalf("merge(a,b).ArchivedAt = %d, want %d", got, tc.want)
			}
			if got := mergeChatPair(b, a).ArchivedAt; got != tc.want {
				t.Fatalf("merge(b,a).ArchivedAt = %d, want %d", got, tc.want)
			}
			requireArchiveLWW(t, a, b)
		})
	}
}

// --- property 3: idempotent + commutative ---------------------------------

func TestWorkspaceMergeIdempotentCommutative(t *testing.T) {
	g := &chatMergeGenerator{r: rand.New(rand.NewSource(20240523))}
	for i := 0; i < mergePropertyCases; i++ {
		a, b := g.randomPair()
		requireMergeIdempotent(t, a)
		requireMergeIdempotent(t, b)
		requireMergeCommutative(t, a, b)
		requireTombstoneAbsorbing(t, a, b)
		requireArchiveLWW(t, a, b)
	}

	stamp := func(ms int64, device string) Stamp {
		return Stamp{HLC: HLC{MS: ms}, Device: device}
	}
	s100, s200 := stamp(100, "dev-a"), stamp(200, "dev-b")
	withTitle := func(title string, titleStamp Stamp, titleOK bool) *ChatMeta {
		m := map[string]Stamp{}
		if titleOK {
			m["title"] = titleStamp
		}
		row := boundaryChat(0, false, m)
		row.Title = title
		return row
	}

	for _, tc := range []struct {
		name   string
		a, b   *ChatMeta
		mutate func(t *testing.T, ab, ba *ChatMeta)
	}{
		{
			name: "newer title stamp wins either direction",
			a:    withTitle("alpha", s100, true),
			b:    withTitle("beta", s200, true),
			mutate: func(t *testing.T, ab, ba *ChatMeta) {
				t.Helper()
				if ab.Title != "beta" || ba.Title != "beta" {
					t.Fatalf("title = %q / %q, want beta", ab.Title, ba.Title)
				}
			},
		},
		{
			name: "same stamp lossy empty loses",
			a:    withTitle("", s100, true),
			b:    withTitle("beta", s100, true),
			mutate: func(t *testing.T, ab, ba *ChatMeta) {
				t.Helper()
				if ab.Title != "beta" || ba.Title != "beta" {
					t.Fatalf("title = %q / %q, want beta", ab.Title, ba.Title)
				}
			},
		},
		{
			name: "unstamped empty loses",
			a:    withTitle("", Stamp{}, false),
			b:    withTitle("beta", Stamp{}, false),
			mutate: func(t *testing.T, ab, ba *ChatMeta) {
				t.Helper()
				if ab.Title != "beta" || ba.Title != "beta" {
					t.Fatalf("title = %q / %q, want beta", ab.Title, ba.Title)
				}
			},
		},
		{
			name: "created_at zero side takes the creation write",
			a:    func() *ChatMeta { row := boundaryChat(0, false, nil); row.CreatedAt = 0; return row }(),
			b:    boundaryChat(0, false, nil),
			mutate: func(t *testing.T, ab, ba *ChatMeta) {
				t.Helper()
				if ab.CreatedAt != 1000 || ba.CreatedAt != 1000 {
					t.Fatalf("created_at = %d / %d, want 1000", ab.CreatedAt, ba.CreatedAt)
				}
			},
		},
		{
			name: "bool tie picks true either direction",
			a:    func() *ChatMeta { row := boundaryChat(0, false, map[string]Stamp{"auto_title": s100}); return row }(),
			b: func() *ChatMeta {
				row := boundaryChat(0, false, map[string]Stamp{"auto_title": s100})
				row.AutoTitle = true
				return row
			}(),
			mutate: func(t *testing.T, ab, ba *ChatMeta) {
				t.Helper()
				if !ab.AutoTitle || !ba.AutoTitle {
					t.Fatalf("auto_title = %v / %v, want true", ab.AutoTitle, ba.AutoTitle)
				}
			},
		},
		{
			name: "both deleted values commute (deleted stamp extracted)",
			a: func() *ChatMeta {
				row := withTitle("alpha", s100, true)
				row.Deleted = true
				row.Fields["deleted"] = s100
				return row
			}(),
			b: func() *ChatMeta {
				row := withTitle("beta", s200, true)
				row.Deleted = true
				row.Fields["deleted"] = s200
				return row
			}(),
			mutate: func(t *testing.T, ab, ba *ChatMeta) {
				t.Helper()
				if !ab.Deleted || !ba.Deleted || ab.Title != "beta" || ba.Title != "beta" {
					t.Fatalf("merged = %+v / %+v, want deleted beta rows", ab, ba)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireMergeIdempotent(t, tc.a)
			requireMergeIdempotent(t, tc.b)
			requireMergeCommutative(t, tc.a, tc.b)
			requireTombstoneAbsorbing(t, tc.a, tc.b)
			requireArchiveLWW(t, tc.a, tc.b)
			if tc.mutate != nil {
				tc.mutate(t, mergeChatPair(tc.a, tc.b), mergeChatPair(tc.b, tc.a))
			}
		})
	}
}

// TestWorkspaceMergeCharacterizationAsymmetries pins the two direction-
// dependent behaviours the file note extracts from the commutativity
// assertions, so they stay visible instead of being silently skipped.
// Neither breaks the tombstone or archive laws: Deleted is a grow-only
// OR, and the archive precondition forbids the equal-stamp tie below.
func TestWorkspaceMergeCharacterizationAsymmetries(t *testing.T) {
	t.Run("deleted stamp keeps destination when both sides deleted", func(t *testing.T) {
		s100 := Stamp{HLC: HLC{MS: 100}, Device: "dev-a"}
		s200 := Stamp{HLC: HLC{MS: 200}, Device: "dev-b"}
		a := boundaryChat(0, true, map[string]Stamp{"deleted": s100})
		b := boundaryChat(0, true, map[string]Stamp{"deleted": s200})
		// mergeTombstone early-returns when the destination is already
		// deleted, so the newer src stamp never replaces it. Deleted
		// itself still absorbs from either side.
		if got := mergeChatPair(a, b).Fields["deleted"]; got != s100 {
			t.Fatalf("merge(a,b) deleted stamp = %+v, want destination stamp %+v", got, s100)
		}
		if got := mergeChatPair(b, a).Fields["deleted"]; got != s200 {
			t.Fatalf("merge(b,a) deleted stamp = %+v, want destination stamp %+v", got, s200)
		}
		requireTombstoneAbsorbing(t, a, b)
	})

	t.Run("equal stamp with two non-empty values keeps destination", func(t *testing.T) {
		s := Stamp{HLC: HLC{MS: 100}, Device: "dev-a"}
		mk := func(title string) *ChatMeta {
			row := boundaryChat(0, false, map[string]Stamp{"title": s})
			row.Title = title
			return row
		}
		a, b := mk("alpha"), mk("beta")
		// Two different non-empty values under one stamp are outside the
		// valid-replica precondition: localFieldWins has no order between
		// them and keeps the destination, in both directions.
		if got := mergeChatPair(a, b).Title; got != "alpha" {
			t.Fatalf("merge(a,b).Title = %q, want destination alpha", got)
		}
		if got := mergeChatPair(b, a).Title; got != "beta" {
			t.Fatalf("merge(b,a).Title = %q, want destination beta", got)
		}
	})
}

// --- property 4: deleted rows ignore later upserts ------------------------

// TestDeletedRowIgnoresLaterFieldWrites pins applyChatUpsert's early
// return: once a row is Deleted, no chat.upsert field write reaches it,
// however new the write's stamp is. It goes through Workspace.Apply so
// the observable behaviour (not just the helper) is what is asserted.
func TestDeletedRowIgnoresLaterFieldWrites(t *testing.T) {
	apply := func(t *testing.T, w *Workspace, seq uint64, typ string, payload map[string]any) {
		t.Helper()
		op, err := NewOp("workspace", "a", seq, HLC{MS: 100 + int64(seq)}, typ, payload)
		if err != nil {
			t.Fatalf("NewOp(%s seq %d): %v", typ, seq, err)
		}
		if err := w.Apply(op); err != nil {
			t.Fatalf("Apply(%s seq %d): %v", typ, seq, err)
		}
	}

	t.Run("upserts after deleting an existing row", func(t *testing.T) {
		w := NewWorkspace("ws-1", 1000)
		apply(t, w, 1, "chat.upsert", map[string]any{
			"id": "c1", "title": "original", "host_id": "h1", "project_id": "p1",
			"created_at": int64(1000), "archived_at": int64(0),
		})
		apply(t, w, 2, "chat.delete", map[string]any{"id": "c1"})
		apply(t, w, 3, "chat.upsert", map[string]any{
			"id": "c1", "title": "revived", "host_id": "h2", "project_id": "p2",
			"model": "model-x", "archived_at": int64(9999), "updated_at": int64(9999),
		})
		apply(t, w, 4, "chat.upsert", map[string]any{"id": "c1", "title": "revived again"})

		row := w.Chats["c1"]
		if row == nil || !row.Deleted {
			t.Fatalf("row = %+v, want it to stay deleted", row)
		}
		if row.Title != "original" || row.HostID != "h1" || row.ProjectID != "p1" ||
			row.Model != "" || row.ArchivedAt != 0 || row.UpdatedAt != 0 {
			t.Fatalf("later upserts changed the deleted row: %+v", row)
		}
	})

	t.Run("upsert after deleting an unknown row", func(t *testing.T) {
		w := NewWorkspace("ws-1", 1000)
		apply(t, w, 1, "chat.delete", map[string]any{"id": "ghost"})
		apply(t, w, 2, "chat.upsert", map[string]any{
			"id": "ghost", "title": "ghost", "host_id": "h9", "archived_at": int64(5000),
		})

		row := w.Chats["ghost"]
		if row == nil || !row.Deleted {
			t.Fatalf("row = %+v, want a bare tombstone", row)
		}
		if row.Title != "" || row.HostID != "" || row.ArchivedAt != 0 {
			t.Fatalf("upsert wrote fields onto the tombstone: %+v", row)
		}
	})
}

// --- fuzz entry -----------------------------------------------------------

// FuzzWorkspaceMerge asserts only the two core laws (tombstone
// absorbing and archive LWW) plus no-panic. `go test` runs the seed
// corpus below as ordinary tests in CI; a real fuzz run is opt-in and
// deliberately not wired into CI. The target is named Fuzz* rather than
// TestFuzz* because Go reserves the Test prefix for *testing.T unit
// tests and rejects a *testing.F parameter under it.
func FuzzWorkspaceMerge(f *testing.F) {
	// Seeds cover the tombstone x archive corners: neither/one/both
	// deleted, archive vs clear under newer/older/equal stamps, and the
	// equal-stamp lossy-empty shape. Args: aDeleted, bDeleted, arch code
	// and stamp code per side, generator seed.
	f.Add(false, false, uint8(0), uint8(0), uint8(0), uint8(0), uint8(1))
	f.Add(true, false, uint8(1), uint8(2), uint8(2), uint8(1), uint8(2))
	f.Add(false, true, uint8(2), uint8(1), uint8(1), uint8(2), uint8(3))
	f.Add(true, true, uint8(1), uint8(1), uint8(0), uint8(0), uint8(4))
	f.Add(false, false, uint8(0), uint8(2), uint8(0), uint8(1), uint8(5))
	f.Add(false, false, uint8(2), uint8(0), uint8(1), uint8(1), uint8(6))
	f.Add(true, false, uint8(2), uint8(0), uint8(3), uint8(3), uint8(7))
	f.Add(false, true, uint8(0), uint8(0), uint8(2), uint8(4), uint8(8))

	stampFromCode := func(code uint8) Stamp {
		return Stamp{
			HLC:    HLC{MS: int64(100 + code/2)},
			Device: mergeTestDevices[int(code%2)],
		}
	}
	archivedFromCode := func(code uint8) int64 {
		return []int64{0, 2500, 5000}[int(code%3)]
	}

	f.Fuzz(func(t *testing.T, aDeleted, bDeleted bool, aArchCode, bArchCode, aStampCode, bStampCode, seed uint8) {
		g := &chatMergeGenerator{r: rand.New(rand.NewSource(int64(seed) + 1))}
		a, b := g.randomPair()

		a.Deleted, b.Deleted = aDeleted, bDeleted
		for row, deleted := range map[*ChatMeta]bool{a: aDeleted, b: bDeleted} {
			if deleted {
				row.Fields["deleted"] = g.stamp()
			} else {
				delete(row.Fields, "deleted")
			}
		}

		a.ArchivedAt = archivedFromCode(aArchCode)
		b.ArchivedAt = archivedFromCode(bArchCode)
		a.Fields["archived_at"] = stampFromCode(aStampCode)
		b.Fields["archived_at"] = stampFromCode(bStampCode)
		if a.Fields["archived_at"] == b.Fields["archived_at"] &&
			a.ArchivedAt != b.ArchivedAt && a.ArchivedAt != 0 && b.ArchivedAt != 0 {
			// Equal stamps are one write: reconcile differing non-zero
			// values to the lossy shape the valid precondition allows.
			if seed%2 == 0 {
				b.ArchivedAt = a.ArchivedAt
			} else {
				b.ArchivedAt = 0
			}
		}

		requireTombstoneAbsorbing(t, a, b)
		requireArchiveLWW(t, a, b)
	})
}
