package app

import (
	"errors"
	"testing"
	"time"

	"jijm/internal/host"
)

// TestRemoteVTAttachmentDropsAStaleReply pins the generation rule the shared
// driver owns: a reply that lands after its surface moved on is closed instead
// of shown, and only the current attempt installs.
func TestRemoteVTAttachmentDropsAStaleReply(t *testing.T) {
	a, posted := appWithDocs(newMemDocStore())
	drain := func() {
		for {
			select {
			case fn := <-posted:
				fn()
			default:
				return
			}
		}
	}

	// Attempt 1 belongs to a surface that already replaced it.
	stalePending := &remoteShellVT{pending: true}
	var installed, failed int
	stale := remoteVTAttach{
		vt:    stalePending,
		gen:   1,
		stale: func(vt *remoteShellVT, gen int) bool { return gen != 2 },
		install: func(*remoteShellVT, host.Conn, terminalScreen) {
			installed++
		},
		fail: func(error) { failed++ },
	}
	conn, screen := newFakeTermConn("stale", 80, 24), newFakeTermScreen()
	a.installRemoteVTAttachment(stale, conn, screen)
	if installed != 0 {
		t.Fatal("a stale reply installed its terminal")
	}
	if !conn.isClosed() || !screen.isClosed() {
		t.Fatal("a stale reply did not close the parts it carried")
	}

	// Attempt 2 is the current one: it installs, and the surface receives it.
	current := &remoteShellVT{pending: true}
	live := remoteVTAttach{
		vt:    current,
		gen:   2,
		stale: func(vt *remoteShellVT, gen int) bool { return gen != 2 },
		install: func(vt *remoteShellVT, conn host.Conn, screen terminalScreen) {
			installed++
			if vt.conn != conn || vt.term != screen {
				t.Error("the install hook saw another attachment")
			}
		},
	}
	conn2, screen2 := newFakeTermConn("live", 80, 24), newFakeTermScreen()
	a.installRemoteVTAttachment(live, conn2, screen2)
	drain()
	if installed != 1 {
		t.Fatalf("installs = %d, want 1", installed)
	}
	if current.pending || current.conn != conn2 || current.term != screen2 {
		t.Fatalf("the current attempt did not install: %+v", current)
	}
	if failed != 0 {
		t.Fatalf("a live reply reported a failure (%d)", failed)
	}
}

// TestRemoteVTAttachmentFailureCarriesAReason pins the failure rule both
// surfaces share: the attempt stops being current, its cancel runs, and the
// surface always receives a reason — an empty error becomes the one message the
// panels show.
func TestRemoteVTAttachmentFailureCarriesAReason(t *testing.T) {
	a, _ := appWithDocs(newMemDocStore())
	var got error
	cancelled := false
	pending := &remoteShellVT{pending: true, cancel: func() { cancelled = true }}
	att := remoteVTAttach{
		vt:    pending,
		gen:   3,
		stale: func(*remoteShellVT, int) bool { return false },
		fail:  func(err error) { got = err },
	}
	a.failRemoteVTAttachment(att, nil)
	if !cancelled {
		t.Fatal("the failed attempt was not cancelled")
	}
	if got == nil || got.Error() != "终端不可用" {
		t.Fatalf("failure reason = %v", got)
	}

	// A failure from an attempt the surface already replaced is ignored.
	calls := 0
	staleAtt := remoteVTAttach{
		vt:    &remoteShellVT{pending: true},
		gen:   1,
		stale: func(*remoteShellVT, int) bool { return true },
		fail:  func(error) { calls++ },
	}
	a.failRemoteVTAttachment(staleAtt, errors.New("late"))
	if calls != 0 {
		t.Fatal("a stale failure reached the surface")
	}
}

// TestRemoteVTAttachmentExitHookIsOptional pins the one behavioural difference
// the merge keeps: a run's screen reports how it ended, the personal shell's
// does not. A Conn that ends invokes the exit hook only when the surface asked
// for one.
func TestRemoteVTAttachmentExitHookIsOptional(t *testing.T) {
	a, posted := appWithDocs(newMemDocStore())
	closed := make(chan error, 1)

	conn := newFakeTermConn("exit", 80, 24)
	att := remoteVTAttach{
		vt:    &remoteShellVT{pending: true},
		gen:   1,
		stale: func(*remoteShellVT, int) bool { return false },
		exit:  func(err error) { closed <- err },
	}
	a.installRemoteVTAttachment(att, conn, newFakeTermScreen())
	_ = conn.Close()
	// The hook is delivered through the app's post queue, which this fixture
	// does not run: drain it while waiting for the exit.
	deadline := time.Now().Add(2 * time.Second)
	for {
		select {
		case fn := <-posted:
			fn()
		case err := <-closed:
			if err != nil {
				t.Fatalf("exit error = %v, want a plain close", err)
			}
			goto installed
		case <-time.After(time.Until(deadline)):
			t.Fatal("the exit hook never ran")
		}
	}
installed:

	// Without the hook nothing is delivered: the shell's drawer has no exit
	// state to record.
	conn2 := newFakeTermConn("shell", 80, 24)
	shell := remoteVTAttach{
		vt:    &remoteShellVT{pending: true},
		gen:   1,
		stale: func(*remoteShellVT, int) bool { return false },
	}
	a.installRemoteVTAttachment(shell, conn2, newFakeTermScreen())
	_ = conn2.Close()
	for {
		select {
		case fn := <-posted:
			fn()
			continue
		default:
		}
		break
	}
}

// TestRemoteVTAttachmentBindsFrameSize checks the wiring both surfaces rely on:
// a Conn that carries framed VT has its size bound to the terminal it feeds, so
// what the client draws is the host's size.
func TestRemoteVTAttachmentBindsFrameSize(t *testing.T) {
	frames := &frameSizedConn{fakeTermConn: newFakeTermConn("sized", 80, 24)}
	screen := newFakeTermScreen()
	bindFrameSize(frames, screen)
	if frames.bound == nil {
		t.Fatal("the conn's frame size was not bound")
	}
	frames.bound(120, 40)
	if cols, rows := screen.Size(); cols != 120 || rows != 40 {
		t.Fatalf("bound size = %dx%d, want 120x40", cols, rows)
	}
}

// frameSizedConn is a fake Conn that also carries framed VT.
type frameSizedConn struct {
	*fakeTermConn
	bound func(cols, rows int)
}

func (c *frameSizedConn) BindFrameSize(fn func(cols, rows int)) { c.bound = fn }
