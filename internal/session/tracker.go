package session

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// Sink receives batched session summaries and buckets.
type Sink interface {
	Write(Batch)
}

// Tracker samples one data channel into 1s buckets and flushes every 5s.
type Tracker struct {
	stats Stats
	sink  Sink

	in, out         atomic.Uint64
	lastIn, lastOut uint64
	upPackets       atomic.Uint64
	downPackets     atomic.Uint64
	lastUpPackets   uint64
	lastDownPackets uint64
	seenUp          uint64
	seenDown        uint64
	downLost        uint64
	downReordered   uint64
	downJitter      float64
	downBase        uint32
	downHighest     uint32
	downLastTS      int64
	downLastArrival int64
	downLostSeen    uint64
	upLost          uint64
	upReordered     uint64
	upJitter        float64
	upLostSeen      uint64
	mu              sync.Mutex
	now             func() time.Time
	start           time.Time
	startMono       time.Time
	bucketIndex     int
	buckets         []Bucket

	done chan struct{}
	wg   sync.WaitGroup
}

// NewTracker creates a tracker using the host clock.
func NewTracker(stats Stats, sink Sink) *Tracker {
	return NewTrackerWithClock(stats, sink, time.Now)
}

// NewTrackerWithClock creates a tracker with an explicit wall clock. The
// duration is measured with a separate monotonic reading.
func NewTrackerWithClock(stats Stats, sink Sink, now func() time.Time) *Tracker {
	if now == nil {
		now = time.Now
	}
	stats.Start = now().UTC()
	return &Tracker{
		stats: stats, sink: sink, now: now, start: stats.Start,
		startMono: time.Now(), done: make(chan struct{}),
	}
}

// Start begins periodic bucket flushes.
func (t *Tracker) Start(ctx context.Context) {
	if t.sink == nil {
		return
	}
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.done:
				return
			case <-ticker.C:
				t.snapshot(false)
			}
		}
	}()
}

// AddIn adds received bytes.
func (t *Tracker) AddIn(n uint64) { t.in.Add(n) }

// AddOut adds sent bytes.
func (t *Tracker) AddOut(n uint64) { t.out.Add(n) }

// AddUpPacket increments the upstream packet count.
func (t *Tracker) AddUpPacket() { t.upPackets.Add(1) }

// SetUpStats updates upstream loss/reorder/jitter.
func (t *Tracker) SetUpStats(lost, reordered uint64, jitter float64) {
	t.mu.Lock()
	t.upLost, t.upReordered, t.upJitter = lost, reordered, jitter
	t.mu.Unlock()
}

// AddDownPacket records a downstream datagram and its send timestamp.
func (t *Tracker) AddDownPacket(seq uint32, sendMS int64) {
	t.downPackets.Add(1)
	now := t.now().UnixMilli()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.downBase == 0 {
		t.downBase = seq
		t.downHighest = seq
		t.seenDown = 1
	} else {
		t.seenDown++
		if seq < t.downHighest {
			t.downReordered++
		} else {
			t.downHighest = seq
		}
	}
	expected := uint64(t.downHighest-t.downBase) + 1
	lost := uint64(0)
	if expected > t.seenDown {
		lost = expected - t.seenDown
	}
	t.downLost = lost
	if sendMS != 0 && t.downLastTS != 0 {
		transit := now - sendMS
		prev := t.downLastArrival - t.downLastTS
		d := transit - prev
		if d < 0 {
			d = -d
		}
		t.downJitter += (float64(d) - t.downJitter) / 16
	}
	t.downLastTS = sendMS
	t.downLastArrival = now
}

func (t *Tracker) snapshot(final bool) {
	in, out := t.in.Load(), t.out.Load()
	di, do := in-t.lastIn, out-t.lastOut
	t.lastIn, t.lastOut = in, out
	up := t.upPackets.Load()
	down := t.downPackets.Load()
	upDelta, downDelta := up-t.lastUpPackets, down-t.lastDownPackets
	t.lastUpPackets, t.lastDownPackets = up, down
	t.mu.Lock()
	lost := t.downLost
	jitter := t.downJitter
	upLost := t.upLost
	upJitter := t.upJitter
	t.mu.Unlock()
	lostDelta := lost - t.downLostSeen
	t.downLostSeen = lost
	upLostDelta := upLost - t.upLostSeen
	t.upLostSeen = upLost
	start := t.start.Add(time.Duration(t.bucketIndex) * time.Second)
	t.bucketIndex++
	if di > 0 || upDelta > 0 || upLostDelta > 0 {
		loss := 0.0
		if denom := upDelta + upLostDelta; denom > 0 {
			loss = float64(upLostDelta) / float64(denom)
		}
		t.buckets = append(t.buckets, Bucket{
			NodeID: t.stats.NodeID, Session: t.stats.Session, Start: start,
			Direction: "up", Bytes: di, Packets: upDelta,
			RTTms: t.stats.RTTms, Loss: loss,
			JitterMs: upJitter, SeqGap: upLostDelta,
		})
	}
	if do > 0 || downDelta > 0 || lostDelta > 0 {
		loss := 0.0
		if denom := downDelta + lostDelta; denom > 0 {
			loss = float64(lostDelta) / float64(denom)
		}
		t.buckets = append(t.buckets, Bucket{
			NodeID: t.stats.NodeID, Session: t.stats.Session, Start: start,
			Direction: "down", Bytes: do, Packets: downDelta,
			RTTms: t.stats.RTTms, Loss: loss,
			JitterMs: jitter, SeqGap: lostDelta,
		})
	}
	if t.sink != nil && !final && len(t.buckets) >= 5 {
		t.flush()
	}
}

func (t *Tracker) flush() {
	if t.sink == nil || len(t.buckets) == 0 {
		return
	}
	batch := Batch{Buckets: append([]Bucket(nil), t.buckets...)}
	t.buckets = t.buckets[:0]
	t.sink.Write(batch)
}

// Stop flushes the final bucket and the session summary.
func (t *Tracker) Stop(reason string) {
	close(t.done)
	t.wg.Wait()
	t.snapshot(true)
	if t.sink == nil {
		return
	}
	t.stats.End = t.now().UTC()
	// NTP can jump; duration must come from the monotonic start reading.
	t.stats.DurationMS = time.Since(t.startMono).Milliseconds()
	t.stats.BytesIn = t.in.Load()
	t.stats.BytesOut = t.out.Load()
	t.stats.CloseReason = reason
	t.sink.Write(Batch{Stats: []Stats{t.stats}, Buckets: append([]Bucket(nil), t.buckets...)})
	t.buckets = nil
}
