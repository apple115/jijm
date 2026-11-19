package app

import (
	"strings"
	"testing"
	"time"

	"jijm/internal/remote"
)

// A paired jijm host is a target for the sidebar's own terminals. The row
// holds no hc address: it follows the host's personal shell through
// host.Terminal()'s shell.attach, exactly as the remote Terminal tab follows a
// run. These tests drive the real remote server fixture, so the wire path is
// the one a paired host sees.

// hostShellFixture gives the app a paired host with a streamable personal
// shell, online, and no hc client of its own.
func hostShellFixture(t *testing.T) (*remotePanelTestFixture, *remotePanelVTHost) {
	t.Helper()
	f := newRemotePanelTestFixture(t)
	f.online()
	vt := f.backend.startShellVT(t)
	f.backend.setShell(remote.ShellTextResult{ShellStatusResult: remote.ShellStatusResult{
		State: "connected", Status: "运行中", Host: "studio", Running: true,
	}})
	return f, vt
}

// hostTerminalItem returns the one host-backed row.
func (f *remotePanelTestFixture) hostTerminalItem() *terminalItem {
	f.t.Helper()
	var item *terminalItem
	f.ui.do(f.t, func() {
		for _, it := range f.app.terminals.items {
			if it.jijmHost != "" {
				item = it
			}
		}
	})
	return item
}

// waitHostTerminal waits for the one host-backed row to satisfy cond.
func (f *remotePanelTestFixture) waitHostTerminal(what string, cond func(*terminalItem) bool) *terminalItem {
	f.t.Helper()
	var item *terminalItem
	waitFor(f.t, what, 10*time.Second, func() bool {
		f.ui.do(f.t, func() {
			item = nil
			for _, it := range f.app.terminals.items {
				if it.jijmHost != "" {
					item = it
				}
			}
		})
		return item != nil && cond(item)
	})
	return item
}

// TestPairedHostTerminalFromSidebar: the + control opens a personal terminal
// on the paired host, its screen streams through shell.attach, typing reaches
// the host's pty, the row survives leaving the page, and a lost host goes to a
// clear waiting state and reattaches when it is back.
func TestPairedHostTerminalFromSidebar(t *testing.T) {
	f, vt := hostShellFixture(t)

	// The sidebar's one way in. This app has no hc client, so the paired
	// host is the only machine a new terminal can open on.
	f.ui.do(t, func() { f.app.newTerminalFromSidebar() })

	item := f.waitHostTerminal("the paired host's terminal row", func(*terminalItem) bool { return true })
	if item.jijmHost != f.hostID {
		t.Fatalf("the row targets host %q, want %q", item.jijmHost, f.hostID)
	}
	if item.address != "" {
		t.Fatalf("a paired host's terminal carries hc address %q", item.address)
	}

	// The host's own screen streams to the client on the host's publish tick.
	vt.term.Feed([]byte("\x1b[32m$ echo hi\x1b[0m\r\nhi\r\n$ "))
	waitFor(t, "the host shell's screen", 10*time.Second, func() bool {
		f.server.Publish()
		var text string
		var live bool
		f.ui.do(t, func() {
			live = item.phase == shellLive && item.screen != nil
			if item.screen != nil {
				text = item.screen.Text()
			}
		})
		return live && strings.Contains(text, "echo hi")
	})

	// Typing goes to the host's pty, the same wire a phone's keys reach.
	f.ui.do(t, func() { _, _ = item.conn.Write([]byte("echo typed\r")) })
	waitFor(t, "the host pty's input", 10*time.Second, func() bool {
		for _, data := range f.backend.vtRaw() {
			if strings.Contains(string(data), "echo typed\r") {
				return true
			}
		}
		return false
	})

	// Leaving the page keeps the row; selecting it again attaches the same
	// host shell from scratch.
	f.ui.do(t, func() { f.app.leaveTerminalPage() })
	if got := f.hostTerminalItem(); got != item {
		t.Fatal("leaving the page dropped the paired host's row")
	}
	f.ui.do(t, func() { f.app.selectTerminal(item) })
	waitFor(t, "the reattached host shell", 10*time.Second, func() bool {
		var live bool
		f.ui.do(t, func() { live = item.phase == shellLive && item.conn != nil })
		return live && f.backend.vtAttachCalls() >= 2
	})

	// The host goes away: the row keeps its last screen and says it is
	// waiting, without pretending to be live.
	f.ui.do(t, func() { f.app.closeRemoteChatLink(f.hostID) })
	f.ui.do(t, func() { f.app.syncTerminals() })
	waitFor(t, "the row's offline state", 10*time.Second, func() bool {
		var phase shellPhase
		var reason string
		f.ui.do(t, func() { phase, reason = item.phase, item.err })
		return phase == shellReconnecting && strings.Contains(reason, "离线")
	})

	// The link comes back the way a reconnect does; the row attaches again.
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	waitFor(t, "the host link back online", 10*time.Second, func() bool {
		var online bool
		f.ui.do(t, func() {
			link := f.app.remoteChatLinkForHost(f.hostID)
			online = link != nil && link.State() == remoteChatOnline
		})
		return online
	})
	f.ui.do(t, func() { f.app.syncTerminals() })
	waitFor(t, "the row's reattach after the host returned", 10*time.Second, func() bool {
		var live bool
		f.ui.do(t, func() { live = item.phase == shellLive && item.conn != nil })
		return live && f.backend.vtAttachCalls() >= 3
	})
}

// TestPairedHostTerminalNamesAnOldHost: a host that predates the host
// interface cannot stream a screen; the row says so instead of retrying an
// attach that can never work.
func TestPairedHostTerminalNamesAnOldHost(t *testing.T) {
	f, _ := hostShellFixture(t)
	linked := false
	f.ui.do(t, func() {
		link := f.app.remoteChatLinkForHost(f.hostID)
		if link != nil {
			linked = true
			link.hostHello.Store(true)
			link.hostAPI.Store(0)
			link.hostDomains.Store(0)
			f.app.newHostTerminal(terminalHostOption{HostID: f.hostID, Label: "studio"})
		}
	})
	if !linked {
		t.Fatal("the fixture's link is missing")
	}
	waitFor(t, "the old host's state", 10*time.Second, func() bool {
		var failed bool
		var reason string
		// Scan the list directly: hostTerminalItem waits on the UI loop itself
		// and would deadlock inside this callback.
		f.ui.do(t, func() {
			for _, item := range f.app.terminals.items {
				if item.jijmHost != "" {
					failed = item.phase == shellFailed
					reason = item.err
				}
			}
		})
		return failed && strings.Contains(reason, "版本过旧")
	})
}

// TestPairedHostTerminalOption: the new terminal's picker offers the paired
// host by its machine name.
func TestPairedHostTerminalOption(t *testing.T) {
	f, _ := hostShellFixture(t)
	rec, ok := f.app.remoteHosts.registry.get(f.hostID)
	if !ok {
		t.Fatal("the fixture's host record is missing")
	}
	var options []terminalHostOption
	f.ui.do(t, func() { options = f.app.terminalHostOptions() })
	found := false
	for _, option := range options {
		if option.HostID != f.hostID {
			continue
		}
		found = true
		if !option.Online {
			t.Fatal("the online paired host is offered as offline")
		}
		want := rec.Name
		if want == "" {
			want = rec.HostID
		}
		if option.Label != want {
			t.Fatalf("paired host label = %q, want %q", option.Label, want)
		}
	}
	if !found {
		t.Fatalf("the picker does not offer the paired host: %+v", options)
	}
}
