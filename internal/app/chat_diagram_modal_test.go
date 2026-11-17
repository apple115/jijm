package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// While the larger view shows one block, that block keeps its room in the
// chat but leaves its page out: another live page under the dialog would
// paint over it and read as the same diagram rendered twice.
func TestChatDiagramViewHidesInlinePage(t *testing.T) {
	text := mermaidFence("sequenceDiagram\n  A->>B: hi")
	f := newDiagramFixture(t, nil, nil, 900)
	f.tester = ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Children(func() {
			f.app.chatMarkdownForItem(c, text, f.origin, "as:1")
		})
		f.app.diagramView(c)
	}, 1200, 800)
	f.tester.Frame()
	f.pump(t)
	inline := f.panes[0]
	inline.finishLoad()
	f.pump(t)
	f.pump(t)
	f.tester.Frame()
	if _, _, placed, _ := inline.state(); placed == 0 {
		t.Fatal("the inline page was not placed before the larger view")
	}

	if err := f.tester.Click("expand diagram"); err != nil {
		t.Fatal(err)
	}
	f.tester.Frame()
	f.pump(t)
	large := f.panes[1]
	large.finishLoad()
	f.pump(t)
	f.pump(t)
	f.tester.Frame()

	_, _, before, _ := inline.state()
	f.tester.Frame()
	_, _, after, _ := inline.state()
	if after != before {
		t.Fatalf("the inline page was placed %d times while the larger view showed it", after-before)
	}
	if _, _, placed, _ := large.state(); placed == 0 {
		t.Fatal("the enlarged page was not placed")
	}

	if err := f.tester.Click("close diagram"); err != nil {
		t.Fatal(err)
	}
	f.tester.Frame()
	f.tester.Frame()
	_, _, closed, _ := inline.state()
	if closed == after {
		t.Fatal("the inline page stayed out of the frame after closing the larger view")
	}
}

// A block whose larger view is open does not hide another block page.
func TestChatDiagramViewKeepsOtherPages(t *testing.T) {
	first := mermaidFence("flowchart TD\n  A-->B")
	second := mermaidFence("flowchart TD\n  B-->C")
	f := newDiagramFixture(t, nil, nil, 900)
	f.tester = ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Children(func() {
			f.app.chatMarkdownForItem(c, first, f.origin, "as:1")
			f.app.chatMarkdownForItem(c, second, f.origin, "as:2")
		})
		f.app.diagramView(c)
	}, 1200, 800)
	f.tester.Frame()
	for range []int{0, 1} {
		f.pump(t)
	}
	panes := append([]*fakeDiagramPane{}, f.panes...)
	if len(panes) != 2 {
		t.Fatalf("inline panes = %d, want 2", len(panes))
	}
	for _, p := range panes {
		p.finishLoad()
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		ready := 0
		for _, e := range f.app.diagrams.entries {
			if e.ready {
				ready++
			}
		}
		if ready == len(panes) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the inline pages never became ready")
		}
		f.pump(t)
	}
	f.tester.Frame()

	if err := f.tester.Click("expand diagram"); err != nil {
		t.Fatal(err)
	}
	f.tester.Frame()
	f.pump(t)
	large := f.panes[2]
	large.finishLoad()
	f.pump(t)
	f.pump(t)
	f.tester.Frame()

	_, _, beforeFirst, _ := panes[0].state()
	_, _, beforeSecond, _ := panes[1].state()
	f.tester.Frame()
	_, _, afterFirst, _ := panes[0].state()
	_, _, afterSecond, _ := panes[1].state()
	if afterFirst != beforeFirst {
		t.Fatal("the enlarged block page was placed while its larger view showed it")
	}
	if afterSecond == beforeSecond {
		t.Fatal("the other block page was kept out of the frame")
	}
}
