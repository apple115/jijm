package iui

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestPoolCoalesceMigrateDropAndLRU(t *testing.T) {
	var mu sync.Mutex
	snaps := make(map[BlockKey]Snapshot)
	ch := make(chan BlockKey, 64)

	pool := NewPool(PoolConfig{
		MaxInstances:   2,
		StreamThrottle: 20 * time.Millisecond,
		OnSnapshot: func(key BlockKey, snap Snapshot) {
			mu.Lock()
			snaps[key] = snap
			mu.Unlock()
			select {
			case ch <- key:
			default:
			}
		},
	})
	defer pool.Close()

	waitFor := func(key BlockKey, pred func(Snapshot) bool) Snapshot {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			mu.Lock()
			s, ok := snaps[key]
			mu.Unlock()
			if ok && pred(s) {
				return s
			}
			select {
			case <-ch:
			case <-deadline:
				t.Fatalf("timed out waiting for %+v (last=%+v)", key, s)
			}
		}
	}

	k1 := BlockKey{ChatID: "c1", ItemID: "stream:1", Ordinal: 0}
	src := `export default function App() {
		const [v, setV] = useState(0);
		return <Slider label="V" min={0} max={100} value={v} onChange={setV} />;
	}`
	pool.Update(k1, src, false)
	s1 := waitFor(k1, func(s Snapshot) bool { return s.Tree != nil })
	sl := findNode(s1.Tree, func(n *VNode) bool { return n.Kind == KindSlider })
	if sl == nil {
		t.Fatal("slider missing")
	}

	for i := 1; i <= 50; i++ {
		pool.Dispatch(k1, sl.HandlerID, float64(i))
	}
	waitFor(k1, func(s Snapshot) bool {
		n := findNode(s.Tree, func(n *VNode) bool { return n.Kind == KindSlider })
		return n != nil && n.NumValue == 50
	})

	k1New := BlockKey{ChatID: "c1", ItemID: "doc:abc", Ordinal: 0}
	pool.MigrateItem("c1", "stream:1", "doc:abc")
	pool.Update(k1New, src, false)
	pool.Reset(k1New)
	waitFor(k1New, func(s Snapshot) bool {
		n := findNode(s.Tree, func(n *VNode) bool { return n.Kind == KindSlider })
		return n != nil && n.NumValue == 0 && !s.Dirty
	})

	for i := 2; i <= 4; i++ {
		k := BlockKey{ChatID: "c2", ItemID: fmt.Sprintf("i%d", i), Ordinal: 0}
		pool.Update(k, `<Text>ok</Text>`, false)
		waitFor(k, func(s Snapshot) bool { return s.Tree != nil })
	}
	pool.mu.Lock()
	live := pool.liveCountLocked()
	pool.mu.Unlock()
	if live > 2 {
		t.Fatalf("expected at most 2 live instances, got %d", live)
	}

	pool.DropChat("c2")
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		pool.mu.Lock()
		remaining := len(pool.entries)
		pool.mu.Unlock()
		if remaining == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("expected DropChat to clear all c2 entries")
}

func TestPoolIntervalActiveChatGating(t *testing.T) {
	var mu sync.Mutex
	snaps := make(map[BlockKey]Snapshot)
	ch := make(chan BlockKey, 64)

	pool := NewPool(PoolConfig{
		MaxInstances:   4,
		StreamThrottle: 20 * time.Millisecond,
		OnSnapshot: func(key BlockKey, snap Snapshot) {
			mu.Lock()
			snaps[key] = snap
			mu.Unlock()
			select {
			case ch <- key:
			default:
			}
		},
	})
	defer pool.Close()

	waitFor := func(key BlockKey, pred func(Snapshot) bool) Snapshot {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			mu.Lock()
			s, ok := snaps[key]
			mu.Unlock()
			if ok && pred(s) {
				return s
			}
			select {
			case <-ch:
			case <-deadline:
				t.Fatalf("timed out waiting for %+v (last=%+v)", key, s)
			}
		}
	}

	src := `export default function App() {
		const [n, setN] = useState(0);
		useInterval(() => setN(v => v + 1), 250);
		return <Metric label="N" value={String(n)} />;
	}`

	k1 := BlockKey{ChatID: "c1", ItemID: "i1", Ordinal: 0}
	k2 := BlockKey{ChatID: "c2", ItemID: "i2", Ordinal: 0}
	pool.SetActiveChat("c1")
	pool.Update(k1, src, false)
	pool.Update(k2, src, false)

	waitFor(k1, func(s Snapshot) bool {
		m := findNode(s.Tree, func(n *VNode) bool { return n.Kind == KindMetric })
		return m != nil && m.Value == "2"
	})

	mu.Lock()
	s2 := snaps[k2]
	mu.Unlock()
	m2 := findNode(s2.Tree, func(n *VNode) bool { return n.Kind == KindMetric })
	if m2 == nil || m2.Value != "0" {
		t.Fatalf("inactive chat c2 should not tick while c1 is active, got %+v", m2)
	}

	pool.SetActiveChat("c2")
	waitFor(k2, func(s Snapshot) bool {
		m := findNode(s.Tree, func(n *VNode) bool { return n.Kind == KindMetric })
		return m != nil && m.Value == "1"
	})
}
