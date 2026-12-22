package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/iui"
)

func iuiShotDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the test source")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	dir := filepath.Join(root, "build", "chat-iui-shots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func newIUIShotFixture(t *testing.T, reply string, dark bool) (*App, *ui.Tester, chan func(), iui.BlockKey) {
	t.Helper()
	a := New("")
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	a.uiBlocks.writeClipboard = func(string) error { return nil }

	root := t.TempDir()
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: root}}
	a.projectsLoaded = true

	now := time.Now()
	c := newChatState("并发吞吐调优", "p1")
	c.meta.ID = "iui00001"
	c.meta.Role = ChatRoleUser
	c.meta.Updated = now.UnixMilli()
	c.items = []ChatItem{
		{
			ID:   "u1",
			Kind: ChatUser,
			Time: now.Add(-2 * time.Minute),
			Text: "帮我估算一下不同 worker 数和 batch size 下的吞吐表现，最好能直接调参数。",
		},
		{
			ID:   "a1",
			Kind: ChatAssistant,
			Time: now.Add(-1 * time.Minute),
			Text: reply,
		},
	}
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	a.chatsLoaded = true

	if dark {
		a.cfg.Theme = "dark"
	} else {
		a.cfg.Theme = "light"
	}
	tt := ui.NewTester(a.View, float32(1280), float32(900))
	tt.SetScale(shotScale)
	tt.SetDark(dark)
	t.Cleanup(func() { a.Stop() })

	key := iui.BlockKey{ChatID: c.meta.ID, ItemID: "a1", Ordinal: 0}
	return a, tt, posted, key
}

func pumpIUIShot(t *testing.T, a *App, tt *ui.Tester, posted chan func(), cond func() bool) {
	t.Helper()
	deadline := time.After(4 * time.Second)
	for {
		tt.Frame()
		if cond() {
			tt.Advance(time.Second)
			tt.Frame()
			return
		}
		select {
		case fn := <-posted:
			fn()
		drain:
			for {
				select {
				case fn2 := <-posted:
					fn2()
				default:
					break drain
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for UI block render; visible text:\n%s", strings.Join(tt.Texts(), "\n"))
		}
	}
}

func TestChatUIBlockShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the Intelligent UI screenshots")
	}
	dir := iuiShotDir(t)

	dashboardReply := "已根据本地压测曲线生成一个实时调参面板，可以直接拖动滑块查看吞吐与内存变化：\n\n```ui\n" + `
export default function App() {
  const [workers, setWorkers] = useState(4);
  const [batch, setBatch] = useState(32);

  const curQps = Math.round(workers * batch * (1 - workers * 0.015));
  const memMB = workers * 48 + Math.round(batch * 1.5);
  const data = useMemo(
    () => [2, 4, 6, 8, 12, 16].map((w) => ({
      label: w + "w",
      qps: Math.round(w * batch * (1 - w * 0.015)),
    })),
    [batch]
  );

  return (
    <Card title="并发吞吐估算" subtitle="jijm 原生 moejs 沙盒 · 零 WebView 实时计算">
      <Stack gap="md">
        <Grid cols={3} gap="sm">
          <Metric label="预估 QPS" value={String(curQps)} delta="+18% vs 基线" tone="accent" />
          <Metric label="预估内存" value={memMB + " MB"} delta="安全阈值内" tone="success" />
          <Metric label="单批延迟" value={(12 + workers * 1.4).toFixed(1) + " ms"} tone="muted" />
        </Grid>
        <Slider label="Workers 并发数" min={1} max={16} step={1} value={workers} onChange={setWorkers} />
        <Slider label="Batch Size" min={8} max={128} step={8} value={batch} onChange={setBatch} />
        <Chart type="bar" title="不同并发度下的吞吐对比" data={data} x="label" y="qps" height={190} />
        <Stack direction="row" gap="sm" align="center">
          <Button variant="primary" onClick={() => setWorkers(w => Math.min(16, w + 4))}>并发 +4</Button>
          <Button onClick={() => jijm.fillDraft("请将配置调整为 workers=" + workers + ", batch=" + batch + "（预估 " + curQps + " QPS）")}>填入草稿</Button>
          <Button variant="ghost" onClick={() => jijm.copy("WORKERS=" + workers + " BATCH=" + batch)}>复制参数</Button>
        </Stack>
      </Stack>
    </Card>
  );
}
` + "```\n"

	t.Run("dashboard light and interactive", func(t *testing.T) {
		a, tt, posted, key := newIUIShotFixture(t, dashboardReply, false)
		pumpIUIShot(t, a, tt, posted, func() bool {
			e := a.uiBlocks.entries[key]
			return e != nil && e.snap.Tree != nil && tt.HasText("并发吞吐估算") && tt.HasText("并发 +4")
		})
		saveShot(t, filepath.Join(dir, "iui-dashboard-light.png"), tt)

		if err := tt.Click("并发 +4"); err != nil {
			t.Fatalf("click 并发 +4: %v", err)
		}
		pumpIUIShot(t, a, tt, posted, func() bool {
			e := a.uiBlocks.entries[key]
			return e != nil && e.snap.Dirty && tt.HasText("225")
		})
		if err := tt.Click("填入草稿"); err != nil {
			t.Fatalf("click 填入草稿: %v", err)
		}
		pumpIUIShot(t, a, tt, posted, func() bool {
			return strings.Contains(a.draft, "workers=8")
		})
		saveShot(t, filepath.Join(dir, "iui-interactive-light.png"), tt)
	})

	workbenchReply := "汇总了近 6 个版本的渲染耗时趋势和待处理项：\n\n```ui\n" + `
const TREND = [
  { ver: "0.1.104", desktop: 18, mobile: 26 },
  { ver: "0.1.105", desktop: 16, mobile: 24 },
  { ver: "0.1.106", desktop: 14, mobile: 21 },
  { ver: "0.1.107", desktop: 11, mobile: 19 },
  { ver: "0.1.108", desktop: 9, mobile: 15 },
  { ver: "0.1.109", desktop: 7, mobile: 12 },
];

const ROWS = [
  { item: "JSX 流式预编译", engine: "moejs", p95: 4.2, status: "已就绪" },
  { item: "状态热更新保留", engine: "hooks", p95: 1.8, status: "已就绪" },
  { item: "图表原生绘制", engine: "mygo/chart", p95: 3.1, status: "已就绪" },
  { item: "沙盒死循环中断", engine: "RunContext", p95: 50.0, status: "保护中" },
];

const COLS = [
  { key: "item", title: "模块", sortable: true },
  { key: "engine", title: "实现", sortable: true },
  { key: "p95", title: "P95 (ms)", align: "end", sortable: true },
  { key: "status", title: "状态", align: "center" },
];

export default function App() {
  const [tab, setTab] = useState("overview");
  const [checked, setChecked] = useState({ a: true, b: true, c: false });
  const doneCount = Object.values(checked).filter(Boolean).length;

  return (
    <Card title="Intelligent UI 性能与检查" subtitle="Dark Mode · 原生 Tabs / Area Chart / Table">
      <Stack gap="md">
        <Stack direction="row" gap="sm" align="center">
          <Badge tone="success">零 WebView</Badge>
          <Badge tone="accent">moejs 沙盒</Badge>
          <Badge tone="muted">按需 Skill</Badge>
        </Stack>
        <Tabs value={tab} onChange={setTab}>
          <Tab title="总览与趋势" value="overview">
            <Stack gap="md">
              <Chart
                type="area"
                title="首帧渲染耗时 (ms)"
                data={TREND}
                x="ver"
                series={[
                  { key: "desktop", label: "macOS", tone: "accent" },
                  { key: "mobile", label: "iOS", tone: "success" },
                ]}
                height={180}
              />
              <Table columns={COLS} rows={ROWS} sortable />
            </Stack>
          </Tab>
          <Tab title="上线清单" value="checklist">
            <Stack gap="sm">
              <Progress label="已完成" value={doneCount} max={3} />
              <Checkbox label="JSX 流式容错与自动补全" checked={checked.a} onChange={(v) => setChecked({ ...checked, a: v })} />
              <Checkbox label="渲染期禁用 HostAction 防注入" checked={checked.b} onChange={(v) => setChecked({ ...checked, b: v })} />
              <Checkbox label="接入 iOS JavaScriptCore 对齐" checked={checked.c} onChange={(v) => setChecked({ ...checked, c: v })} />
            </Stack>
          </Tab>
        </Tabs>
        <Divider />
        <Stack direction="row" gap="sm" align="center">
          <Progress label="验证覆盖" value={doneCount} max={3} />
          <Button variant="primary" onClick={() => jijm.openFile("internal/app/chat_iui_view.go", 1)}>打开渲染器</Button>
        </Stack>
      </Stack>
    </Card>
  );
}
` + "```\n"

	t.Run("workbench dark", func(t *testing.T) {
		a, tt, posted, key := newIUIShotFixture(t, workbenchReply, true)
		pumpIUIShot(t, a, tt, posted, func() bool {
			e := a.uiBlocks.entries[key]
			return e != nil && e.snap.Tree != nil && tt.HasText("Intelligent UI 性能与检查") && tt.HasText("首帧渲染耗时")
		})
		saveShot(t, filepath.Join(dir, "iui-workbench-dark.png"), tt)
	})
}
