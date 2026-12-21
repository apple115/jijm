package remote

import (
	"sync"
	"time"
)

// Screen cast delivery pacing. The encoder produces frames in bursts (a
// keyframe can be ten average frames in one write), and on a slow link an
// unpaced write pushes those bursts into the transport's send buffer, where
// they age for seconds while fresher frames wait behind them. The pacer
// spreads writes at 1.4x the encoding bitrate with a small burst allowance;
// a frame that would have to wait too long for tokens is dropped whole and
// the capture loop recovers with a keyframe, so the viewer sees a brief
// glitch instead of a growing freeze.
const (
	screenCastPacingTenths   = 14 // 1.4x the configured bitrate, in tenths
	screenCastBurstDuration  = 30 * time.Millisecond
	screenCastMinBurstBytes  = 8 * 1024
	screenCastMaxBurstBytes  = 256 * 1024
	screenCastMaxPacerWait   = 100 * time.Millisecond
	screenCastPacerRefillCap = time.Second
)

// framePacer is a token bucket over encoded frame bytes. Reserve reports
// how long the caller should wait before writing; it deducts the tokens
// only when the frame is accepted.
type framePacer struct {
	mu            sync.Mutex
	rateBytesPSec float64
	burstBytes    float64
	tokens        float64
	last          time.Time
	now           func() time.Time
}

func framePacerParams(bitrate int) (rateBytesPSec, burstBytes float64) {
	if bitrate < 1 {
		bitrate = 1
	}
	rateBytesPSec = float64(bitrate) * screenCastPacingTenths / 10 / 8
	burstBytes = rateBytesPSec * screenCastBurstDuration.Seconds()
	if burstBytes < screenCastMinBurstBytes {
		burstBytes = screenCastMinBurstBytes
	}
	if burstBytes > screenCastMaxBurstBytes {
		burstBytes = screenCastMaxBurstBytes
	}
	return rateBytesPSec, burstBytes
}

func newFramePacer(bitrate int) *framePacer {
	rate, burst := framePacerParams(bitrate)
	return &framePacer{
		rateBytesPSec: rate,
		burstBytes:    burst,
		tokens:        burst,
		now:           time.Now,
	}
}

// setBitrate retunes the bucket to a new encoding bitrate (the viewer
// statistics feedback loop). Outstanding tokens are clamped into the new
// burst window so a step down does not leave a stale allowance behind.
func (p *framePacer) setBitrate(bitrate int) {
	if p == nil {
		return
	}
	rate, burst := framePacerParams(bitrate)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rateBytesPSec = rate
	p.burstBytes = burst
	if p.tokens > burst {
		p.tokens = burst
	}
	if p.tokens < -burst {
		p.tokens = -burst
	}
}

// reserve spends n bytes of tokens. A non-keyframe whose wait would exceed
// screenCastMaxPacerWait is rejected without spending tokens, so the caller
// drops it and asks for a keyframe. A keyframe is always accepted and sent
// immediately; its debt is forgiven below -burstBytes so recovery does not
// turn into a keyframe storm on a slow link.
func (p *framePacer) reserve(n int, keyframe bool) (wait time.Duration, accepted bool) {
	if p == nil {
		return 0, true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refillLocked(p.now())
	size := float64(n)
	if p.tokens >= size {
		p.tokens -= size
		return 0, true
	}
	deficit := size - p.tokens
	wait = time.Duration(deficit / p.rateBytesPSec * float64(time.Second))
	if keyframe {
		p.tokens -= size
		if p.tokens < -p.burstBytes {
			p.tokens = -p.burstBytes
		}
		return 0, true
	}
	if wait > screenCastMaxPacerWait {
		return wait, false
	}
	p.tokens -= size
	return wait, true
}

func (p *framePacer) refillLocked(now time.Time) {
	if p.last.IsZero() {
		p.last = now
		return
	}
	if !now.After(p.last) {
		return
	}
	elapsed := now.Sub(p.last)
	if elapsed > screenCastPacerRefillCap {
		elapsed = screenCastPacerRefillCap
	}
	p.last = now
	p.tokens += p.rateBytesPSec * elapsed.Seconds()
	if p.tokens > p.burstBytes {
		p.tokens = p.burstBytes
	}
}

// screenCastStatsReport is one viewer measurement window: frames that
// arrived, sequence gaps, stalls longer than 200 ms, keyframe requests the
// viewer had to make, and the window length. A window with no frames at
// all is the worst signal of all.
type screenCastStatsReport struct {
	Frames           int
	SeqGaps          int
	Freezes          int
	KeyframeRequests int
	WindowMS         int
}

// clamp zeroes negative fields; reports come from the viewer, so treat
// them as untrusted measurements.
func (r *screenCastStatsReport) clamp() {
	if r.Frames < 0 {
		r.Frames = 0
	}
	if r.SeqGaps < 0 {
		r.SeqGaps = 0
	}
	if r.Freezes < 0 {
		r.Freezes = 0
	}
	if r.KeyframeRequests < 0 {
		r.KeyframeRequests = 0
	}
	if r.WindowMS < 0 {
		r.WindowMS = 0
	}
}

func (r screenCastStatsReport) bad() bool {
	return r.Freezes > 0 || r.SeqGaps > 2 || r.KeyframeRequests > 0 ||
		(r.WindowMS >= 1000 && r.Frames == 0)
}

const (
	screenCastRateFloorBps = 400_000
	screenCastRateCutDiv   = 4 // bad window: bitrate * 3/4
	screenCastRateGrowPct  = 10
)

// screenCastRateController turns viewer statistics into a bitrate ladder
// between the floor and the session's configured cap: multiplicative cut
// on a bad window, gradual +10% recovery on good ones. It only ever
// produces bitrates inside [floor, cap].
type screenCastRateController struct {
	mu        sync.Mutex
	current   int
	capBps    int
	floorBps  int
	reports   int
	badRounds int
}

func newScreenCastRateController(capBps int) *screenCastRateController {
	if capBps < 1 {
		capBps = 1
	}
	floor := screenCastRateFloorBps
	if capBps/screenCastRateCutDiv > floor {
		floor = capBps / screenCastRateCutDiv
	}
	if floor > capBps {
		floor = capBps
	}
	return &screenCastRateController{current: capBps, capBps: capBps, floorBps: floor}
}

// apply folds one report into the ladder and reports the (possibly
// unchanged) bitrate.
func (r *screenCastRateController) apply(report screenCastStatsReport) (bps int, changed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reports++
	next := r.current
	if report.bad() {
		r.badRounds++
		next = r.current * 3 / 4
	} else {
		next = r.current + r.current*screenCastRateGrowPct/100
		if next == r.current {
			next = r.current + 1
		}
	}
	if next < r.floorBps {
		next = r.floorBps
	}
	if next > r.capBps {
		next = r.capBps
	}
	changed = next != r.current
	r.current = next
	return r.current, changed
}

func (r *screenCastRateController) currentBps() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.current
}
