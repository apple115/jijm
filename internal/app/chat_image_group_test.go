package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func chatImageRectsOverlap(a, b chatImageRect) bool {
	return a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H
}

func TestChatImageGroupRectsLayout(t *testing.T) {
	const width = 520
	for n := 1; n <= 9; n++ {
		for _, expanded := range []bool{false, true} {
			rects, h := chatImageGroupRects(n, width, expanded)
			want := n
			if !expanded && n > 4 {
				want = 4
			}
			if len(rects) != want {
				t.Fatalf("n=%d expanded=%v: %d rects, want %d", n, expanded, len(rects), want)
			}
			for i, r := range rects {
				if r.Index != i {
					t.Fatalf("n=%d expanded=%v: rect %d has Index %d", n, expanded, i, r.Index)
				}
				if r.X < 0 || r.Y < 0 || r.X+r.W > width+0.01 || r.Y+r.H > h+0.01 {
					t.Fatalf("n=%d expanded=%v: rect %+v escapes %dx%g block", n, expanded, r, width, h)
				}
				wantMore := 0
				if !expanded && n > 4 && i == 3 {
					wantMore = n - 4
				}
				if r.More != wantMore {
					t.Fatalf("n=%d expanded=%v: rect %d More=%d, want %d", n, expanded, i, r.More, wantMore)
				}
				for j := i + 1; j < len(rects); j++ {
					if chatImageRectsOverlap(r, rects[j]) {
						t.Fatalf("n=%d expanded=%v: rects %d and %d overlap: %+v vs %+v", n, expanded, i, j, r, rects[j])
					}
				}
			}
		}
	}
	// Folded height is capped: 9 images take the same height as 4.
	_, h4 := chatImageGroupRects(4, width, false)
	_, h9 := chatImageGroupRects(9, width, false)
	if h4 != h9 {
		t.Fatalf("folded heights: 4 images %g, 9 images %g, want equal (capped)", h4, h9)
	}
	_, h9x := chatImageGroupRects(9, width, true)
	if h9x <= h9 {
		t.Fatalf("expanded height %g should exceed folded %g", h9x, h9)
	}
	// 2: two equal side-by-side cells.
	two, _ := chatImageGroupRects(2, width, false)
	if len(two) != 2 || two[0].W != two[1].W || two[0].Y != two[1].Y || two[1].X <= two[0].X {
		t.Fatalf("n=2 rects = %+v, want two equal side-by-side cells", two)
	}
	// 3: one large cell plus two stacked small cells of equal size.
	three, _ := chatImageGroupRects(3, width, false)
	if len(three) != 3 || three[0].W <= three[1].W || three[0].H <= three[1].H ||
		three[1].W != three[2].W || three[1].H != three[2].H || three[2].Y <= three[1].Y {
		t.Fatalf("n=3 rects = %+v, want large + two stacked small cells", three)
	}
	if rects, h := chatImageGroupRects(0, width, false); rects != nil || h != 0 {
		t.Fatalf("n=0 = %v, %g, want nil, 0", rects, h)
	}
}

func groupImagePaths(t *testing.T, n int) []string {
	t.Helper()
	dir := t.TempDir()
	paths := make([]string, n)
	for i := range paths {
		paths[i] = writeTestPNG(t, dir, fmt.Sprintf("g%d.png", i), 800, 600)
	}
	return paths
}

func TestMarkdownImageGroupFoldsAndExpands(t *testing.T) {
	paths := groupImagePaths(t, 5)
	var toks []string
	for i, p := range paths {
		toks = append(toks, fmt.Sprintf("![s%d](%s)", i+1, p))
	}
	text := strings.Join(toks, " ")
	a, _, _ := imageLinkTester(t, paths[0][:strings.LastIndex(paths[0], "/")], text)
	origin := a.chatFileOriginFor(a.active())
	tt := ui.NewTester(func() {
		ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			a.chatMarkdownForItem(text, origin, "as:grp")
		})
	}, float32(900), float32(700))
	tt.Frame()

	for _, label := range []string{"chat image s1", "chat image s2", "chat image s3", "chat image s4"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("folded group missing %q; texts=%q", label, tt.Texts())
		}
	}
	if _, ok := tt.Find("chat image s5"); ok {
		t.Fatal("folded group should not render the 5th image cell")
	}
	if _, ok := tt.Find("+1"); !ok {
		t.Fatalf("folded group missing +1 overflow; texts=%q", tt.Texts())
	}
	if err := tt.Click("展开全部 · 共 5 张"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("chat image s5"); !ok {
		t.Fatalf("expanded group missing 5th image; texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("+1"); ok {
		t.Fatal("expanded group should not show the +N overflow")
	}
	if _, ok := tt.Find("收起"); !ok {
		t.Fatalf("expanded group missing collapse toggle; texts=%q", tt.Texts())
	}
	// A cell still opens the existing preview path.
	if err := tt.Click("chat image s5"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.imagePreview.open {
		t.Fatalf("clicking expanded cell did not open preview; preview=%+v", a.imagePreview)
	}
}

func waitForAssistantImage(t *testing.T, tt *ui.Tester, posted <-chan func(), path string) {
	t.Helper()
	want := "image " + path
	deadline := time.After(5 * time.Second)
	for {
		for drained := true; drained; {
			select {
			case fn := <-posted:
				fn()
			default:
				drained = false
			}
		}
		tt.Frame()
		if _, ok := tt.Find(want); ok {
			return
		}
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatalf("assistant group missing %q; texts=%q", want, tt.Texts())
		}
	}
}

func TestAssistantImageGroupFoldsAndExpands(t *testing.T) {
	paths := groupImagePaths(t, 6)
	text := strings.Join(paths, "\n\n")
	a, tt, posted := imageLinkTester(t, paths[0][:strings.LastIndex(paths[0], "/")], text)
	waitForAssistantImage(t, tt, posted, paths[0])
	if _, ok := tt.Find("+2"); !ok {
		t.Fatalf("folded assistant group missing +2 overflow; texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("image " + paths[5]); ok {
		t.Fatal("folded assistant group should not render the 6th image")
	}
	if err := tt.Click("展开全部 · 共 6 张"); err != nil {
		t.Fatal(err)
	}
	waitForAssistantImage(t, tt, posted, paths[5])
	if r, ok := tt.Find("image " + paths[5]); ok && r.Y+r.H > 600 {
		tt.Scroll(ui.Point{X: 550, Y: 360}, 0, r.Y+r.H-500)
		tt.Frame()
	}
	if err := tt.Click("image " + paths[5]); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.imagePreview.open || a.imagePreview.src == nil {
		t.Fatalf("clicking expanded assistant image did not open preview: %+v", a.imagePreview)
	}
}
