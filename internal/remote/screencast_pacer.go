package remote

import (
	"sync"
	"time"
)

const (
	screenCastPacingTenths   = 14
	screenCastBurstDuration  = 30 * time.Millisecond
	screenCastMinBurstBytes  = 8 * 1024
	screenCastMaxBurstBytes  = 256 * 1024
	screenCastMaxPacerWait   = 100 * time.Millisecond
	screenCastPacerRefillCap = time.Second
)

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

type screenCastStatsReport struct {
	Frames           int
	SeqGaps          int
	Freezes          int
	KeyframeRequests int
	WindowMS         int
}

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
	screenCastRateCutDiv   = 4
	screenCastRateGrowPct  = 10
)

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
