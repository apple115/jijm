package screencast

import (
	"testing"
	"time"
)

func TestFrameControlRequestKeyFrameThrottlesAndConsumes(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	control := &FrameControl{now: func() time.Time { return now }}

	var nilControl *FrameControl
	nilControl.RequestKeyFrame() // must not panic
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

	// Inside the throttle interval a repeat request is folded away...
	now = now.Add(keyFrameRequestInterval - time.Millisecond)
	control.RequestKeyFrame()
	if control.PendingKeyFrameRequest() {
		t.Fatal("throttled request pended")
	}
	// ...and once the interval passes it pends again.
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
