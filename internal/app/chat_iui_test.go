package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/iui"
)

type iuiFixture struct {
	app    *App
	tester *ui.Tester
	posted chan func()
	origin chatFileOrigin
	text   *ui.Signal[string]
}

func newIUIFixture(t *testing.T, initial string) *iuiFixture {
	t.Helper()
	a := New("")
	chat := a.active()
	f := &iuiFixture{
		app:    a,
		posted: make(chan func(), 64),
		origin: chatFileOrigin{ChatID: chat.meta.ID},
		text:   ui.NewSignal(initial),
	}
	a.post = func(fn func()) { f.posted <- fn }
	a.uiBlocks.writeClipboard = func(string) error { return nil }
	f.tester = ui.NewTester(func() {
		ui.ScrollView().Children(func() {
			ui.Dynamic(func() {
				f.app.chatMarkdownForItem(f.text.Get(), f.origin, "as:1")
			})
		})
	}, 900, 720)
	t.Cleanup(func() {
		a.Stop()
	})
	return f
}

func (f *iuiFixture) pumpUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		f.tester.Frame()
		if cond() {
			return
		}
		select {
		case fn := <-f.posted:
			fn()

		drain:
			for {
				select {
				case fn2 := <-f.posted:
					fn2()
				default:
					break drain
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for condition; visible text:\n%s", strings.Join(f.tester.Texts(), "\n"))
		}
	}
}

func hasText(tt *ui.Tester, want string) bool {
	for _, s := range tt.Texts() {
		if strings.Contains(s, want) {
			return true
		}
	}
	return false
}

func TestChatUIBlockRenderInteractAndFillDraft(t *testing.T) {
	md := "```ui\n" + `
export default function App() {
  jijm.fillDraft("should-be-ignored");
  const [count, setCount] = useState(1);
  const [workers, setWorkers] = useState(4);
  const data = useMemo(() => [
    { name: "a", qps: workers * 10 },
    { name: "b", qps: workers * 20 },
  ], [workers]);
  const cols = [{ key: "name", title: "Name" }, { key: "qps", title: "QPS", align: "end" }];
  return (
    <Card title="Bench Card" subtitle="Native render">
      <Grid cols={2}>
        <Metric label="Count" value={String(count)} tone="accent" />
        <Metric label="Workers" value={String(workers)} />
      </Grid>
      <Slider label="Scale" min={1} max={16} step={1} value={workers} onChange={setWorkers} />
      <Chart type="bar" data={data} x="name" y="qps" height={160} />
      <Table columns={cols} rows={data} sortable />
      <Stack direction="row" gap="sm">
        <Button variant="primary" onClick={() => setCount(c => c + 1)}>Increment</Button>
        <Button onClick={() => jijm.fillDraft("picked=" + count)}>Use Result</Button>
      </Stack>
    </Card>
  );
}` + "\n```\n"

	f := newIUIFixture(t, md)
	key := iui.BlockKey{ChatID: f.origin.ChatID, ItemID: "as:1", Ordinal: 0}
	f.pumpUntil(t, func() bool {
		e := f.app.uiBlocks.entries[key]
		return e != nil && e.snap.Tree != nil && hasText(f.tester, "Bench Card") && hasText(f.tester, "Increment")
	})

	if f.app.draft != "" {
		t.Fatalf("render-phase fillDraft leaked into draft: %q", f.app.draft)
	}

	if err := f.tester.Click("Increment"); err != nil {
		t.Fatalf("failed to click Increment button: %v; texts=%v", err, f.tester.Texts())
	}
	f.pumpUntil(t, func() bool {
		e := f.app.uiBlocks.entries[key]
		return e != nil && e.snap.Dirty && hasText(f.tester, "2")
	})

	if err := f.tester.Click("Use Result"); err != nil {
		t.Fatalf("failed to click Use Result button: %v", err)
	}
	f.pumpUntil(t, func() bool {
		return strings.Contains(f.app.draft, "picked=2")
	})
}

func TestChatUIBlockStreamingPreservesStateAndCleanup(t *testing.T) {
	base := "```ui\n" + `
export default function App() {
  const [n, setN] = useState(1);
  return (
    <Card title="Live">
      <Metric label="Count" value={"val:" + n} />
      <Button onClick={() => setN(v => v + 1)}>Add</Button>
    </Card>
  );
}` + "\n```\n"

	f := newIUIFixture(t, base)
	f.pumpUntil(t, func() bool { return hasText(f.tester, "val:1") })

	if err := f.tester.Click("Add"); err != nil {
		t.Fatalf("failed to click Add: %v", err)
	}
	f.pumpUntil(t, func() bool { return hasText(f.tester, "val:2") })

	updated := strings.Replace(base, "</Card>", "<Text>Streamed</Text></Card>", 1)
	f.text.Set(updated)
	f.pumpUntil(t, func() bool {
		return hasText(f.tester, "Streamed") && hasText(f.tester, "val:2")
	})

	f.app.dropChatUIBlocks(f.origin.ChatID)
	if len(f.app.uiBlocks.entries) != 0 {
		t.Fatalf("expected entries cleared, got %d", len(f.app.uiBlocks.entries))
	}
	if f.app.uiBlockViews != nil && len(f.app.uiBlockViews.revs) != 0 {
		t.Fatalf("expected view revs cleared, got %d", len(f.app.uiBlockViews.revs))
	}
}

func TestChatUIBlockClosedErrorFallback(t *testing.T) {
	md := "```ui\nexport default function App() { return <Card><Broken }\n```\n"
	f := newIUIFixture(t, md)
	key := iui.BlockKey{ChatID: f.origin.ChatID, ItemID: "as:1", Ordinal: 0}
	f.pumpUntil(t, func() bool {
		e := f.app.uiBlocks.entries[key]
		return e != nil && e.snap.Err != ""
	})

	if !hasText(f.tester, "<Broken") {
		t.Fatalf("expected fallback code block text, got: %v", f.tester.Texts())
	}
}

func TestChatUIBlockUseIntervalAutoTicksAndPauses(t *testing.T) {
	md := "```ui\n" + `
export default function App() {
  const [n, setN] = useState(0);
  const [running, setRunning] = useState(true);
  useInterval(() => {
    jijm.fillDraft("tick-leak");
    setN(v => v + 1);
  }, running ? 250 : null);
  return (
    <Card title="Auto Clock">
      <Metric label="Ticks" value={"tick:" + n} />
      <Button onClick={() => setRunning(false)}>Pause</Button>
    </Card>
  );
}` + "\n```\n"

	f := newIUIFixture(t, md)
	key := iui.BlockKey{ChatID: f.origin.ChatID, ItemID: "as:1", Ordinal: 0}
	f.pumpUntil(t, func() bool {
		return hasText(f.tester, "tick:2")
	})
	if f.app.draft != "" {
		t.Fatalf("tick leaked fillDraft into draft: %q", f.app.draft)
	}

	if err := f.tester.Click("Pause"); err != nil {
		t.Fatalf("failed to click Pause: %v", err)
	}
	f.pumpUntil(t, func() bool {
		e := f.app.uiBlocks.entries[key]
		return e != nil && len(e.snap.Intervals) == 0
	})
}
