package localstore

import (
	"fmt"
	"math/rand"
	"reflect"
	"testing"

	"jijm/internal/doc"
)

type syncPropOpView struct {
	Doc     string
	Device  string
	Seq     uint64
	HLC     doc.HLC
	Type    string
	Payload string
}

func syncPropProject(ops []doc.Op) []syncPropOpView {
	out := make([]syncPropOpView, len(ops))
	for i, op := range ops {
		out[i] = syncPropOpView{
			Doc:     op.Doc,
			Device:  op.Device,
			Seq:     op.Seq,
			HLC:     op.HLC,
			Type:    op.Type,
			Payload: string(op.Payload),
		}
	}
	return out
}

func syncPropLess(a, b doc.Op) bool {
	if a.Device != b.Device {
		return a.Device < b.Device
	}
	return a.Seq < b.Seq
}

func syncPropHasSeq(logOps []doc.Op, device string, seq uint64) bool {
	for _, op := range logOps {
		if op.Device == device && op.Seq == seq {
			return true
		}
	}
	return false
}

func selectSyncOpsOracle(logOps []doc.Op, localVV, peerVV doc.VV) ([]doc.Op, bool) {
	ordered := append([]doc.Op(nil), logOps...)
	for i := 1; i < len(ordered); i++ {
		for j := i; j > 0 && syncPropLess(ordered[j], ordered[j-1]); j-- {
			ordered[j], ordered[j-1] = ordered[j-1], ordered[j]
		}
	}

	selected := make([]doc.Op, 0, len(ordered))
	for _, op := range ordered {
		if op.Seq > peerVV[op.Device] {
			selected = append(selected, op)
		}
	}

	for device, local := range localVV {
		if peerVV[device] >= local {
			continue
		}
		for seq := peerVV[device] + 1; seq <= local; seq++ {
			if !syncPropHasSeq(logOps, device, seq) {
				return selected, false
			}
		}
	}
	return selected, true
}

func syncPropOp(device string, seq uint64, tag string) doc.Op {
	return doc.Op{
		V:       doc.Schema,
		Doc:     SyncWorkspaceDoc,
		Device:  device,
		Seq:     seq,
		HLC:     doc.HLC{MS: int64(seq) * 100, Counter: uint32(seq)},
		Type:    "project.upsert",
		Payload: []byte(fmt.Sprintf(`{"id":%q}`, tag)),
	}
}

func syncPropRandomDevices(r *rand.Rand) []string {
	all := []string{"dev-a", "dev-b", "dev-c", "dev-d"}
	return all[:1+r.Intn(len(all))]
}

func syncPropRandomLog(r *rand.Rand, devices []string) []doc.Op {
	var ops []doc.Op
	for di, device := range devices {
		tail := r.Intn(7)
		for seq := uint64(1); seq <= uint64(tail); seq++ {
			if r.Intn(4) == 0 {
				continue
			}
			ops = append(ops, syncPropOp(device, seq, fmt.Sprintf("%d-%d", di, seq)))
		}
		if len(ops) > 0 && r.Intn(2) == 0 {
			dup := ops[r.Intn(len(ops))]
			dup.Payload = []byte(fmt.Sprintf(`{"dup":%d}`, r.Intn(1000)))
			dup.Type = "chat.upsert"
			ops = append(ops, dup)
		}
	}
	if len(ops) > 0 {
		r.Shuffle(len(ops), func(i, j int) { ops[i], ops[j] = ops[j], ops[i] })
	}
	if r.Intn(6) == 0 {
		ops = ops[:0]
	}
	if r.Intn(5) == 0 {
		ops = nil
	}
	return ops
}

func syncPropRandomVV(r *rand.Rand, devices []string) doc.VV {
	if r.Intn(5) == 0 {
		return nil
	}
	vv := doc.VV{}
	for _, device := range devices {
		switch r.Intn(6) {
		case 0, 1:
		case 2:
			vv[device] = 0
		default:
			vv[device] = uint64(r.Intn(9))
		}
	}
	if r.Intn(8) == 0 {
		vv["dev-ghost"] = uint64(r.Intn(4))
	}
	return vv
}

func TestSelectSyncOpsRandomizedProperty(t *testing.T) {
	r := rand.New(rand.NewSource(20261225))
	for tc := 0; tc < 500; tc++ {
		devices := syncPropRandomDevices(r)
		logOps := syncPropRandomLog(r, devices)
		before := syncPropProject(logOps)
		localVV := syncPropRandomVV(r, devices)
		peerVV := syncPropRandomVV(r, devices)

		got, gotComplete := selectSyncOps(logOps, localVV, peerVV)
		want, wantComplete := selectSyncOpsOracle(logOps, localVV, peerVV)

		if after := syncPropProject(logOps); !reflect.DeepEqual(after, before) {
			t.Fatalf("case %d: selectSyncOps mutated its input log\nbefore: %+v\nafter:  %+v", tc, before, after)
		}
		if gotComplete != wantComplete {
			t.Fatalf("case %d: complete = %v, want %v\nlocalVV=%v peerVV=%v log=%+v",
				tc, gotComplete, wantComplete, localVV, peerVV, before)
		}
		if gotView, wantView := syncPropProject(got), syncPropProject(want); !reflect.DeepEqual(gotView, wantView) {
			t.Fatalf("case %d: selected mismatch\nlocalVV=%v peerVV=%v log=%+v\ngot:  %+v\nwant: %+v",
				tc, localVV, peerVV, before, gotView, wantView)
		}
	}
}

func TestSelectSyncOpsEdgeCases(t *testing.T) {
	a1 := syncPropOp("dev-a", 1, "a1")
	a2 := syncPropOp("dev-a", 2, "a2")
	a3 := syncPropOp("dev-a", 3, "a3")
	a4 := syncPropOp("dev-a", 4, "a4")
	b1 := syncPropOp("dev-b", 1, "b1")
	b3 := syncPropOp("dev-b", 3, "b3")

	dupFirst := syncPropOp("dev-a", 2, "dup-first")
	dupSecond := syncPropOp("dev-a", 2, "dup-second")
	dupSecond.Type = "chat.upsert"

	cases := []struct {
		name     string
		log      []doc.Op
		local    doc.VV
		peer     doc.VV
		want     []doc.Op
		complete bool
	}{
		{
			name:     "empty log and nil version vectors",
			complete: true,
		},
		{
			name:     "gap inside local range",
			log:      []doc.Op{a1, a3},
			local:    doc.VV{"dev-a": 3},
			complete: false,
			want:     []doc.Op{a1, a3},
		},
		{
			name:     "unsorted input with duplicate sequence keeps stable order",
			log:      []doc.Op{b3, dupFirst, a1, dupSecond, b1},
			local:    doc.VV{"dev-a": 2, "dev-b": 1},
			peer:     doc.VV{"dev-a": 1},
			want:     []doc.Op{dupFirst, dupSecond, b1, b3},
			complete: true,
		},
		{
			name:     "peer ahead of local yields uncovered newer ops",
			log:      []doc.Op{a4, a1, a3, a2},
			local:    doc.VV{"dev-a": 2},
			peer:     doc.VV{"dev-a": 3},
			want:     []doc.Op{a4},
			complete: true,
		},
		{
			name:     "peer far ahead yields empty selection",
			log:      []doc.Op{a4, a1, a3, a2},
			local:    doc.VV{"dev-a": 2},
			peer:     doc.VV{"dev-a": 9},
			complete: true,
		},
		{
			name:     "local range references device without ops",
			log:      []doc.Op{a1},
			local:    doc.VV{"dev-a": 1, "dev-b": 1},
			complete: false,
			want:     []doc.Op{a1},
		},
		{
			name:     "nil peer selects whole log sorted",
			log:      []doc.Op{b1, a2, a1, b3},
			local:    doc.VV{"dev-a": 2, "dev-b": 1},
			want:     []doc.Op{a1, a2, b1, b3},
			complete: true,
		},
		{
			name:     "explicit zero entries",
			log:      []doc.Op{a1},
			local:    doc.VV{"dev-a": 0},
			peer:     doc.VV{"dev-a": 0},
			want:     []doc.Op{a1},
			complete: true,
		},
		{
			name:     "empty log behind peer",
			local:    doc.VV{"dev-a": 2},
			complete: false,
		},
		{
			name:     "local version ahead references unknown device",
			local:    doc.VV{"dev-z": 1},
			complete: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, gotComplete := selectSyncOps(tc.log, tc.local, tc.peer)
			oracle, oracleComplete := selectSyncOpsOracle(tc.log, tc.local, tc.peer)
			if gotComplete != tc.complete {
				t.Fatalf("complete = %v, want %v", gotComplete, tc.complete)
			}
			if oracleComplete != tc.complete {
				t.Fatalf("oracle complete = %v, want %v", oracleComplete, tc.complete)
			}
			if !reflect.DeepEqual(syncPropProject(got), syncPropProject(tc.want)) {
				t.Fatalf("selected = %+v, want %+v", syncPropProject(got), syncPropProject(tc.want))
			}
			if !reflect.DeepEqual(syncPropProject(got), syncPropProject(oracle)) {
				t.Fatalf("production selected = %+v, oracle = %+v", syncPropProject(got), syncPropProject(oracle))
			}
		})
	}
}

func syncPropCoversOracle(a, b doc.VV) bool {
	for device, seq := range b {
		if seq > 0 && a[device] < seq {
			return false
		}
	}
	return true
}

func TestVVUnionCoversProperties(t *testing.T) {
	r := rand.New(rand.NewSource(20261226))
	devices := []string{"dev-a", "dev-b", "dev-c", "dev-d"}
	for tc := 0; tc < 400; tc++ {
		a := syncPropRandomVV(r, devices)
		b := syncPropRandomVV(r, devices)

		if !a.Covers(a) || !b.Covers(b) {
			t.Fatalf("case %d: covers is not reflexive\n a=%v b=%v", tc, a, b)
		}
		if !a.Covers(nil) {
			t.Fatalf("case %d: %v does not cover an empty vector", tc, a)
		}
		if got, want := a.Covers(b), syncPropCoversOracle(a, b); got != want {
			t.Fatalf("case %d: a.Covers(b) = %v, want %v\n a=%v b=%v", tc, got, want, a, b)
		}

		u := a.Union(b)
		if !u.Covers(a) || !u.Covers(b) {
			t.Fatalf("case %d: union %v does not cover both\n a=%v b=%v", tc, u, a, b)
		}
		if other := b.Union(a); !reflect.DeepEqual(u, other) {
			t.Fatalf("case %d: union is not commutative\n a.Union(b)=%v b.Union(a)=%v", tc, u, other)
		}
		if again := u.Union(u); !reflect.DeepEqual(u, again) {
			t.Fatalf("case %d: union is not idempotent\n u=%v u.Union(u)=%v", tc, u, again)
		}
		if nilUnion := u.Union(nil); !reflect.DeepEqual(u, nilUnion) {
			t.Fatalf("case %d: union with nil changed %v into %v", tc, u, nilUnion)
		}

		expected := doc.VV{}
		for device, seq := range a {
			if seq > expected[device] {
				expected[device] = seq
			}
		}
		for device, seq := range b {
			if seq > expected[device] {
				expected[device] = seq
			}
		}
		if !reflect.DeepEqual(u, expected) {
			t.Fatalf("case %d: union = %v, want per-device max %v\n a=%v b=%v", tc, u, expected, a, b)
		}

		positive := doc.VV{}
		for device, seq := range a {
			if seq > 0 {
				positive[device] = seq
			}
		}
		if self := a.Union(a); !reflect.DeepEqual(self, positive) {
			t.Fatalf("case %d: a.Union(a) = %v, want %v", tc, self, positive)
		}
	}
}
