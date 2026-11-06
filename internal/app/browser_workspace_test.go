package app

import "testing"

type fakeBrowserDevTools struct {
	fakeBrowserPane
	opened        bool
	opens, closes int
}

func (p *fakeBrowserDevTools) OpenDevTools()          { p.opened = true; p.opens++ }
func (p *fakeBrowserDevTools) CloseDevTools()         { p.opened = false; p.closes++ }
func (p *fakeBrowserDevTools) IsDevToolsOpened() bool { return p.opened }

var _ browserDevTools = browserView{}

func TestBrowserWorkspaceDevToolsTargetsPage(t *testing.T) {
	a, tt := inspectorLayoutFixture()
	pane := &fakeBrowserDevTools{}
	a.setBrowserPane(pane)
	a.inspector.width = 700
	tt.Frame()
	if err := tt.Click("browser devtools"); err != nil {
		t.Fatal(err)
	}
	if !pane.opened || pane.opens != 1 {
		t.Fatal("page inspector did not open")
	}
	if err := tt.Click("browser devtools"); err != nil {
		t.Fatal(err)
	}
	if pane.opened || pane.closes != 1 {
		t.Fatal("page inspector did not close")
	}
	a.inspector.width = 320
	tt.Frame()
	if _, ok := tt.Find("browser devtools"); ok {
		t.Fatal("narrow panel exposes wide tools")
	}
	a.inspector.width = 700
	a.setBrowserPane(&fakeBrowserPane{})
	tt.Frame()
	if _, ok := tt.Find("browser devtools"); ok {
		t.Fatal("unsupported pane exposes fake inspector action")
	}
}
