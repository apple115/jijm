package remote

import (
	"sync"
	"time"
)

const (
	screenCastPacingTenths   = 14
	screenCastBurstDuration  = 30 * time.Millisecond
	screenCastBurstCongested = 10 * time.Millisecond
	screenCastMinBurstBytes  = 8 * 1024
	screenCastMaxBurstBytes  = 256 * 1024
	screenCastMaxPacerWait   = 100 * time.Millisecond
	screenCastPacerRefillCap = time.Second
)

type framePacer struct {
	mu            sync.Mutex
	rateBytesPSec float64
	burstBytes    float64
	burstDuration time.Duration
	bitrateBps    int
	tokens        float64
	last          time.Time
	now           func() time.Time
}

func framePacerParams(bitrate int, burstDuration time.Duration) (rateBytesPSec, burstBytes float64) {
	if bitrate < 1 {
		bitrate = 1
	}
	if burstDuration <= 0 {
		burstDuration = screenCastBurstDuration
	}
	rateBytesPSec = float64(bitrate) * screenCastPacingTenths / 10 / 8
	burstBytes = rateBytesPSec * burstDuration.Seconds()
	if burstBytes < screenCastMinBurstBytes {
		burstBytes = screenCastMinBurstBytes
	}
	if burstBytes > screenCastMaxBurstBytes {
		burstBytes = screenCastMaxBurstBytes
	}
	return rateBytesPSec, burstBytes
}

func newFramePacer(bitrate int) *framePacer {
	rate, burst := framePacerParams(bitrate, screenCastBurstDuration)
	return &framePacer{
		rateBytesPSec: rate,
		burstBytes:    burst,
		burstDuration: screenCastBurstDuration,
		bitrateBps:    bitrate,
		tokens:        burst,
		now:           time.Now,
	}
}

func (p *framePacer) setBitrate(bitrate int) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.bitrateBps = bitrate
	p.retuneLocked()
}

// setBurstDuration shrinks the token burst while the receiver reports
// a standing queue, and restores it on a clean link. Smaller bursts
// mean the pacer drips frames into a congested bottleneck instead of
// dumping a burst that then sits in its queue.
func (p *framePacer) setBurstDuration(d time.Duration) {
	if p == nil || d <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.burstDuration == d {
		return
	}
	p.burstDuration = d
	p.retuneLocked()
}

func (p *framePacer) retuneLocked() {
	rate, burst := framePacerParams(p.bitrateBps, p.burstDuration)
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

// wouldReject reports whether reserve(n, false) would reject a
// non-keyframe of n bytes right now, without consuming tokens. Used
// as a pre-encode gate: frames pacing would certainly drop should
// not be encoded at all.
func (p *framePacer) wouldReject(n int) bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refillLocked(p.now())
	size := float64(n)
	if p.tokens >= size {
		return false
	}
	deficit := size - p.tokens
	wait := time.Duration(deficit / p.rateBytesPSec * float64(time.Second))
	return wait > screenCastMaxPacerWait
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
	// AgeMinMS is the receiver's rolling minimum frame age (baseline,
	// cancels cross-machine clock skew) and AgeP95MS the window's p95.
	// Queueing delay estimate = AgeP95MS - AgeMinMS. HasAge is false
	// when the receiver could not measure ages (e.g. clock skew makes
	// ages negative); the controller then falls back to AIMD.
	AgeMinMS int
	AgeP95MS int
	HasAge   bool
}

// queueDelayMS estimates bottleneck queueing from frame ages.
func (r screenCastStatsReport) queueDelayMS() int {
	if !r.HasAge {
		return 0
	}
	if d := r.AgeP95MS - r.AgeMinMS; d > 0 {
		return d
	}
	return 0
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
	if r.AgeMinMS < 0 {
		r.AgeMinMS = 0
	}
	if r.AgeP95MS < 0 {
		r.AgeP95MS = 0
	}
	const maxAgeMS = 120_000
	if r.AgeMinMS > maxAgeMS {
		r.AgeMinMS = maxAgeMS
	}
	if r.AgeP95MS > maxAgeMS {
		r.AgeP95MS = maxAgeMS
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
	// Delay-aware growth/cut thresholds on estimated queueing delay.
	screenCastQueueCutMS      = 75 // cut before freezes appear
	screenCastQueueHoldMS     = 25 // stop growing into a standing queue
	screenCastQueueGrowMS     = 10 // clean link: grow faster than AIMD
	screenCastRateFastGrowPct = 25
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
	// Slow start at half the cap: opening at full rate on an unknown
	// link builds a queue in the first window that then takes seconds
	// to drain. Fast growth (+25%/clean window) reaches the cap in
	// ~4 windows on a clean link.
	initial := capBps / 2
	if initial < floor {
		initial = floor
	}
	return &screenCastRateController{current: initial, capBps: capBps, floorBps: floor}
}

func (r *screenCastRateController) apply(report screenCastStatsReport) (bps int, changed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reports++
	next := r.current
	qdelay := report.queueDelayMS()
	switch {
	case report.bad():
		r.badRounds++
		next = r.current * 3 / 4
	case report.HasAge && qdelay > screenCastQueueCutMS:
		// Queue is building even though no frame has frozen yet;
		// cut now instead of waiting for loss/freeze signals.
		r.badRounds++
		next = r.current * 3 / 4
	case report.HasAge && qdelay > screenCastQueueHoldMS:
		// Standing queue: hold rate, let the pacer drain it.
		next = r.current
	case report.HasAge && qdelay < screenCastQueueGrowMS:
		next = r.current + r.current*screenCastRateFastGrowPct/100
		if next == r.current {
			next = r.current + 1
		}
	default:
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
