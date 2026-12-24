package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

func connectedShell() remote.ShellTextResult {
	return remote.ShellTextResult{
		ShellStatusResult: remote.ShellStatusResult{
			State: "connected", Status: "Connected", Host: "studio", Cwd: "/work", Running: true,
		},
		Text: "shell boot", AtMS: 1,
	}
}

func (f *remotePanelTestFixture) shellFrame(tt *ui.Tester) { f.ui.do(f.t, tt.Frame) }

func (f *remotePanelTestFixture) shellClick(tt *ui.Tester, label string) {
	f.t.Helper()
	var err error
	f.ui.do(f.t, func() { err = tt.Click(label) })
	if err != nil {
		f.t.Fatalf("click %q: %v", label, err)
	}
}

func (f *remotePanelTestFixture) shellKey(tt *ui.Tester, mods ui.Modifiers, key ui.Key) {
	f.ui.do(f.t, func() { tt.Key(mods, key) })
}

func (f *remotePanelTestFixture) shellFind(tt *ui.Tester, label string) bool {
	f.t.Helper()
	var ok bool
	f.ui.do(f.t, func() { _, ok = tt.Find(label) })
	return ok
}

func (f *remotePanelTestFixture) shellType(tt *ui.Tester, text string) {
	f.ui.do(f.t, func() { tt.Type(text) })
}

func (f *remotePanelTestFixture) waitRemoteShellVT(tt *ui.Tester, what string, cond func() bool) {
	f.t.Helper()
	waitFor(f.t, what, 10*time.Second, func() bool {
		f.server.Publish()
		f.shellFrame(tt)
		var ok bool
		f.ui.do(f.t, func() { ok = cond() })
		return ok
	})
}
