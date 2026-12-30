package model

import (
	"testing"
	"time"
)

func TestFrameControlRequestKeyFrameThrottlesAndConsumes(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	control := &FrameControl{now: func() time.Time { return now }}

	var nilControl *FrameControl
	nilControl.RequestKeyFrame()
	if nilControl.PendingKeyFrameRequest() || nilControl.ConsumeKeyFrameRequest() {
		t.Fatal("nil FrameControl reported a pending request")
	}

	control.RequestKeyFrame()
	if !control.PendingKeyFrameRequest() {
		t.Fatal("first request did not pend")
	}
	if !control.ConsumeKeyFrameRequest() {
		t.Fatal("take did not consume the request")
	}
	if control.ConsumeKeyFrameRequest() {
		t.Fatal("consumed request stayed pending")
	}

	now = now.Add(keyFrameRequestInterval - time.Millisecond)
	control.RequestKeyFrame()
	if control.PendingKeyFrameRequest() {
		t.Fatal("throttled request pended")
	}

	now = now.Add(time.Millisecond)
	control.RequestKeyFrame()
	if !control.PendingKeyFrameRequest() {
		t.Fatal("request after the throttle interval did not pend")
	}
}

func TestFrameControlBitrateRequest(t *testing.T) {
	control := &FrameControl{}
	control.SetBitrateBps(0)
	if control.DesiredBitrateBps() != 0 {
		t.Fatal("zero bitrate request was stored")
	}
	control.SetBitrateBps(2_000_000)
	if control.DesiredBitrateBps() != 2_000_000 {
		t.Fatalf("desired bitrate = %d, want 2000000", control.DesiredBitrateBps())
	}
	if bps, changed := control.TakeBitrateBps(12_000_000); !changed || bps != 2_000_000 {
		t.Fatalf("take = %d changed=%v, want 2000000/true", bps, changed)
	}
	if _, changed := control.TakeBitrateBps(2_000_000); changed {
		t.Fatal("consumed bitrate request changed again")
	}
	control.SetBitrateBps(2_000_000)
	if _, changed := control.TakeBitrateBps(2_000_000); changed {
		t.Fatal("request equal to current bitrate reported a change")
	}
}

func TestFrameControlShouldEncodeGate(t *testing.T) {
	var nilControl *FrameControl
	if !nilControl.ShouldEncode(1000) {
		t.Fatal("nil control must allow encoding")
	}
	control := &FrameControl{}
	if !control.ShouldEncode(1000) {
		t.Fatal("unset gate must allow encoding")
	}
	control.EncodeGate = func(estimatedBytes int) bool { return estimatedBytes < 500 }
	if control.ShouldEncode(499) != true || control.ShouldEncode(500) != false {
		t.Fatal("gate result not consulted")
	}
}

func TestFrameControlFrameSkipMod(t *testing.T) {
	var nilControl *FrameControl
	if nilControl.ShouldSkipFrame() {
		t.Fatal("nil control must not skip")
	}
	control := &FrameControl{}
	if control.ShouldSkipFrame() {
		t.Fatal("default mod must keep all frames")
	}
	control.SetFrameSkipMod(2)
	// Keep 1 of every 2 calls.
	skips := 0
	for range 10 {
		if control.ShouldSkipFrame() {
			skips++
		}
	}
	if skips != 5 {
		t.Fatalf("mod=2 skips over 10 calls = %d, want 5", skips)
	}
	control.SetFrameSkipMod(0) // clamped to 1
	if control.ShouldSkipFrame() {
		t.Fatal("mod clamped to 1 must keep all frames")
	}
}
