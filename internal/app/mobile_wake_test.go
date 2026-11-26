package app

import (
	"io"
	"sync/atomic"
	"testing"
)

func TestPublishWakeConnWakesOnlyWhenOutputArrives(t *testing.T) {
	conn := newFakeTermConn("t7", 80, 24)
	var wakes atomic.Int32
	w := publishWakeConn{terminalConn: conn, wake: func() { wakes.Add(1) }}

	conn.feed("hi")
	buf := make([]byte, 8)
	n, err := w.Read(buf)
	if n != 2 || err != nil {
		t.Fatalf("Read = %d, %v, want 2, nil", n, err)
	}
	if got := wakes.Load(); got != 1 {
		t.Fatalf("wakes after output = %d, want 1", got)
	}

	if cols, rows := w.Size(); cols != 80 || rows != 24 {
		t.Fatalf("Size = %dx%d, want 80x24", cols, rows)
	}
	if err := w.Resize(90, 30); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if _, err := w.Write([]byte("x")); err != nil {
		t.Fatalf("Write: %v", err)
	}

	conn.end(nil)
	n, err = w.Read(buf)
	if n != 0 || err != io.EOF {
		t.Fatalf("Read after end = %d, %v, want 0, EOF", n, err)
	}
	if got := wakes.Load(); got != 1 {
		t.Fatalf("wake fired on a read that carried no output: %d", got)
	}

	if w.Done() == nil {
		t.Fatal("Done did not pass through")
	}
	if w.Err() != nil {
		t.Fatalf("Err = %v, want nil", w.Err())
	}
}

func TestPublishWakeConnWithNilWakeStillReads(t *testing.T) {
	conn := newFakeTermConn("t7", 80, 24)
	w := publishWakeConn{terminalConn: conn}
	conn.feed("ok")
	buf := make([]byte, 8)
	if n, err := w.Read(buf); n != 2 || err != nil {
		t.Fatalf("Read = %d, %v, want 2, nil", n, err)
	}
}

func TestTouchItemsNotifiesTheChat(t *testing.T) {
	var woke atomic.Int32
	c := &chatState{touch: func() { woke.Add(1) }}
	c.touchItems()
	if c.itemsRev != 1 {
		t.Fatalf("itemsRev = %d, want 1", c.itemsRev)
	}
	if got := woke.Load(); got != 1 {
		t.Fatalf("touch calls = %d, want 1", got)
	}

	bare := &chatState{}
	bare.touchItems()
	if bare.itemsRev != 1 {
		t.Fatalf("itemsRev without a touch = %d, want 1", bare.itemsRev)
	}
}

func TestMobileWakeHelpersTolerateNoHost(t *testing.T) {
	a := &App{}
	a.mobileStateChanged()
	a.mobileWakePublish()
}
