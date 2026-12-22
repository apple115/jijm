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

	// Burst slider updates; last value wins.
	for i := 1; i <= 50; i++ {
		pool.Dispatch(k1, sl.HandlerID, float64(i))
	}
	waitFor(k1, func(s Snapshot) bool {
		n := findNode(s.Tree, func(n *VNode) bool { return n.Kind == KindSlider })
		return n != nil && n.NumValue == 50
	})

	// Migrate streaming item ID -> committed ID keeps state!
	k1New := BlockKey{ChatID: "c1", ItemID: "doc:abc", Ordinal: 0}
	pool.MigrateItem("c1", "stream:1", "doc:abc")
	pool.Update(k1New, src, false)
	pool.Reset(k1New)
	waitFor(k1New, func(s Snapshot) bool {
		n := findNode(s.Tree, func(n *VNode) bool { return n.Kind == KindSlider })
		return n != nil && n.NumValue == 0 && !s.Dirty
	})

	// LRU eviction caps live instances at 2.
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

	// DropChat clears c2 cleanly.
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
