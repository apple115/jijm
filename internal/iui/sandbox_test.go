package iui

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func findNode(n *VNode, pred func(*VNode) bool) *VNode {
	if n == nil {
		return nil
	}
	if pred(n) {
		return n
	}
	for _, ch := range n.Children {
		if got := findNode(ch, pred); got != nil {
			return got
		}
	}
	return nil
}

func TestSandboxCounterAndStreamingPreservesState(t *testing.T) {
	inst, err := NewInstance()
	if err != nil {
		t.Fatalf("NewInstance: %v", err)
	}
	defer inst.Close()

	src1 := `
export default function App() {
  const [count, setCount] = useState(1);
  const doubled = useMemo(() => count * 2, [count]);
  return (
    <Card title="Counter">
      <Metric label="Value" value={count + "/" + doubled} />
      <Button onClick={() => setCount(c => c + 1)}>Inc</Button>
    </Card>
  );
}`
	snap := inst.EvalSource(src1, true)
	if snap.Err != "" || snap.Tree == nil {
		t.Fatalf("initial eval failed: %+v", snap)
	}
	btn := findNode(snap.Tree, func(n *VNode) bool { return n.Kind == KindButton })
	if btn == nil || btn.HandlerID == "" {
		t.Fatalf("button not found in %+v", snap.Tree)
	}

	snap, _ = inst.Dispatch(btn.HandlerID, nil)
	if !snap.Dirty {
		t.Fatalf("expected dirty after state update")
	}
	metric := findNode(snap.Tree, func(n *VNode) bool { return n.Kind == KindMetric })
	if metric == nil || metric.Value != "2/4" {
		t.Fatalf("expected metric 2/4, got %+v", metric)
	}

	broken := src1 + "\nconst half = "
	snap = inst.EvalSource(broken, true)
	if snap.Err != "" || snap.Tree == nil {
		t.Fatalf("streaming error should preserve last good tree, got %+v", snap)
	}
	metric = findNode(snap.Tree, func(n *VNode) bool { return n.Kind == KindMetric })
	if metric == nil || metric.Value != "2/4" {
		t.Fatalf("expected preserved metric 2/4, got %+v", metric)
	}

	src2 := strings.Replace(src1, "</Card>", "<Text>Added</Text></Card>", 1)
	snap = inst.EvalSource(src2, false)
	if snap.Err != "" || snap.Tree == nil {
		t.Fatalf("hot reload failed: %+v", snap)
	}
	metric = findNode(snap.Tree, func(n *VNode) bool { return n.Kind == KindMetric })
	if metric == nil || metric.Value != "2/4" {
		t.Fatalf("expected hot-reload to preserve state 2/4, got %+v", metric)
	}
	if added := findNode(snap.Tree, func(n *VNode) bool { return n.Kind == KindText && n.Text == "Added" }); added == nil {
		t.Fatalf("expected new sibling text node")
	}

	snap = inst.Reset()
	if snap.Dirty || snap.Err != "" {
		t.Fatalf("reset failed: %+v", snap)
	}
	metric = findNode(snap.Tree, func(n *VNode) bool { return n.Kind == KindMetric })
	if metric == nil || metric.Value != "1/2" {
		t.Fatalf("expected reset metric 1/2, got %+v", metric)
	}
}

func TestSandboxSecurityAndLimits(t *testing.T) {
	t.Run("infinite loop interrupted", func(t *testing.T) {
		inst, err := newInstanceWithLimits(defaultMemoryLimit, 40*time.Millisecond)
		if err != nil {
			t.Fatalf("newInstance: %v", err)
		}
		defer inst.Close()

		start := time.Now()
		snap := inst.EvalSource(`export default function App() { while (true) {} return <Text>never</Text>; }`, false)
		elapsed := time.Since(start)
		if snap.Err == "" {
			t.Fatalf("expected timeout error, got %+v", snap)
		}
		if elapsed > 500*time.Millisecond {
			t.Fatalf("interrupt took too long: %v", elapsed)
		}
	})

	t.Run("eval and Function blocked", func(t *testing.T) {
		inst, err := NewInstance()
		if err != nil {
			t.Fatalf("NewInstance: %v", err)
		}
		defer inst.Close()

		snap := inst.EvalSource(`export default function App() { return <Text>{eval("1+1")}</Text>; }`, false)
		if snap.Err == "" {
			t.Fatalf("expected eval to fail, got %+v", snap)
		}
		snap = inst.EvalSource(`export default function App() { return <Text>{new Function("return 1")()}</Text>; }`, false)
		if snap.Err == "" {
			t.Fatalf("expected Function constructor to fail, got %+v", snap)
		}
	})

	t.Run("memory limit enforced", func(t *testing.T) {
		inst, err := newInstanceWithLimits(4<<20, 200*time.Millisecond)
		if err != nil {
			t.Fatalf("newInstance: %v", err)
		}
		defer inst.Close()

		snap := inst.EvalSource(`
export default function App() {
  const arr = [];
  for (let i = 0; i < 200000; i++) arr.push("xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx");
  return <Text>{arr.length}</Text>;
}`, false)
		if snap.Err == "" {
			t.Fatalf("expected memory limit error, got %+v", snap)
		}
	})

	t.Run("render-phase actions ignored while click dispatch emits", func(t *testing.T) {
		inst, err := NewInstance()
		if err != nil {
			t.Fatalf("NewInstance: %v", err)
		}
		defer inst.Close()

		snap := inst.EvalSource(`
export default function App() {
  jijm.sendReply("prompt-injected");
  jijm.fillDraft("prompt-injected");
  return (
    <Stack>
      <Button onClick={() => {
        jijm.fillDraft("draft ok");
        jijm.openFile("internal/app/app.go", 12);
        jijm.copy("copied");
      }}>Run</Button>
    </Stack>
  );
}`, false)
		if snap.Err != "" || snap.Tree == nil {
			t.Fatalf("eval failed: %+v", snap)
		}
		btn := findNode(snap.Tree, func(n *VNode) bool { return n.Kind == KindButton })
		if btn == nil {
			t.Fatalf("button missing")
		}
		_, actions := inst.Dispatch(btn.HandlerID, nil)
		if len(actions) != 3 {
			t.Fatalf("expected 3 click actions, got %+v", actions)
		}
		if actions[0].Kind != ActionFillDraft || actions[0].Text != "draft ok" {
			t.Fatalf("unexpected action[0]: %+v", actions[0])
		}
		if actions[1].Kind != ActionOpenFile || actions[1].Path != "internal/app/app.go" || actions[1].Line != 12 {
			t.Fatalf("unexpected action[1]: %+v", actions[1])
		}
		if actions[2].Kind != ActionCopy || actions[2].Text != "copied" {
			t.Fatalf("unexpected action[2]: %+v", actions[2])
		}
	})
}

func TestSandboxHTMLFallbackAliases(t *testing.T) {
	inst, err := NewInstance()
	if err != nil {
		t.Fatalf("NewInstance: %v", err)
	}
	defer inst.Close()

	snap := inst.EvalSource(`
export default function App() {
  const [v, setV] = useState(50);
  return (
    <div style={{ display: "flex", flexDirection: "row", gap: 8 }}>
      <input type="range" min="0" max="100" value={v} onChange={setV} />
      <button onClick={() => setV(80)}>Max</button>
    </div>
  );
}`, false)
	if snap.Err != "" || snap.Tree == nil {
		t.Fatalf("html fallback failed: %+v", snap)
	}
	if snap.Tree.Kind != KindStack || snap.Tree.Direction != "row" {
		t.Fatalf("expected flex row stack, got %+v", snap.Tree)
	}
	slider := findNode(snap.Tree, func(n *VNode) bool { return n.Kind == KindSlider })
	if slider == nil || slider.NumValue != 50 {
		t.Fatalf("expected slider value 50, got %+v", slider)
	}
	snap, _ = inst.Dispatch(slider.HandlerID, 72.0)
	slider = findNode(snap.Tree, func(n *VNode) bool { return n.Kind == KindSlider })
	if slider == nil || slider.NumValue != 72 {
		t.Fatalf("expected updated slider 72, got %+v", slider)
	}
}

func TestValidateAndNormalizeCaps(t *testing.T) {

	root := &VNode{Kind: KindStack}
	for i := 0; i < MaxNodes; i++ {
		root.Children = append(root.Children, &VNode{Kind: KindText, Text: "x"})
	}
	if _, err := ValidateAndNormalize(root); err == nil {
		t.Fatal("expected node count limit error")
	}

	deep := &VNode{Kind: KindText, Text: "leaf"}
	for i := 0; i < MaxDepth+1; i++ {
		deep = &VNode{Kind: KindStack, Children: []*VNode{deep}}
	}
	if _, err := ValidateAndNormalize(deep); err == nil {
		t.Fatal("expected depth limit error")
	}

	rows := make([]map[string]any, MaxTableRows+10)
	for i := range rows {
		rows[i] = map[string]any{"a": fmt.Sprint(i)}
	}
	tbl := &VNode{Kind: KindTable, Rows: rows}
	got, err := ValidateAndNormalize(tbl)
	if err != nil {
		t.Fatalf("unexpected table error: %v", err)
	}
	if len(got.Rows) != MaxTableRows {
		t.Fatalf("expected %d rows, got %d", MaxTableRows, len(got.Rows))
	}
	if !IsWideTree(got) {
		t.Fatal("expected table to be wide")
	}
}

func TestSandboxUseIntervalClampPauseAndGuardrails(t *testing.T) {
	inst, err := NewInstance()
	if err != nil {
		t.Fatalf("NewInstance: %v", err)
	}
	defer inst.Close()

	src := `
export default function App() {
  const [n, setN] = useState(0);
  const [running, setRunning] = useState(true);
  useInterval(() => {
    jijm.sendReply("blocked");
    jijm.fillDraft("blocked");
    setN(v => v + 1);
  }, running ? 10 : null);
  useInterval(() => {}, running ? 90000 : null);
  useInterval(() => {}, running ? 500 : null);
  return (
    <Card title="Timer">
      <Metric label="Tick" value={String(n)} />
      <Button onClick={() => setRunning(r => !r)}>{running ? "Pause" : "Resume"}</Button>
    </Card>
  );
}`
	snap := inst.EvalSource(src, false)
	if snap.Err != "" || snap.Tree == nil {
		t.Fatalf("eval failed: %+v", snap)
	}
	if len(snap.Intervals) != MaxIntervalsBlock {
		t.Fatalf("expected %d capped intervals, got %+v", MaxIntervalsBlock, snap.Intervals)
	}
	if snap.Intervals[0].DelayMS != MinIntervalMS {
		t.Fatalf("expected clamped min delay %d, got %d", MinIntervalMS, snap.Intervals[0].DelayMS)
	}
	if snap.Intervals[1].DelayMS != MaxIntervalMS {
		t.Fatalf("expected clamped max delay %d, got %d", MaxIntervalMS, snap.Intervals[1].DelayMS)
	}

	snap = inst.Tick(snap.Intervals[0].ID)
	if snap.Err != "" {
		t.Fatalf("tick failed: %+v", snap)
	}
	if snap.Dirty {
		t.Fatalf("passive tick should not mark snapshot dirty")
	}
	metric := findNode(snap.Tree, func(n *VNode) bool { return n.Kind == KindMetric })
	if metric == nil || metric.Value != "1" {
		t.Fatalf("expected tick value 1, got %+v", metric)
	}

	btn := findNode(snap.Tree, func(n *VNode) bool { return n.Kind == KindButton })
	if btn == nil {
		t.Fatal("pause button missing")
	}
	snap, actions := inst.Dispatch(btn.HandlerID, nil)
	if len(actions) != 0 {
		t.Fatalf("expected no leaked actions, got %+v", actions)
	}
	if len(snap.Intervals) != 0 {
		t.Fatalf("expected intervals cleared when paused, got %+v", snap.Intervals)
	}

	errSnap := inst.EvalSource(`
export default function App() {
  useInterval(() => { throw new Error("boom"); }, 300);
  return <Text>ok</Text>;
}`, false)
	if len(errSnap.Intervals) != 1 {
		t.Fatalf("expected 1 interval before error, got %+v", errSnap.Intervals)
	}
	errSnap = inst.Tick(errSnap.Intervals[0].ID)
	if errSnap.Err == "" {
		t.Fatalf("expected tick error, got %+v", errSnap)
	}
	if len(errSnap.Intervals) != 0 {
		t.Fatalf("expected intervals stopped after error, got %+v", errSnap.Intervals)
	}
}
