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
	start           time.Time
	bucketIndex     int
	buckets         []Bucket

	done chan struct{}
	wg   sync.WaitGroup
}

func NewTracker(stats Stats, sink Sink) *Tracker {
	stats.Start = time.Now()
	return &Tracker{stats: stats, sink: sink, start: stats.Start, done: make(chan struct{})}
}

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

func (t *Tracker) AddIn(n uint64)  { t.in.Add(n) }
func (t *Tracker) AddOut(n uint64) { t.out.Add(n) }

func (t *Tracker) snapshot(final bool) {
	in, out := t.in.Load(), t.out.Load()
	di, do := in-t.lastIn, out-t.lastOut
	t.lastIn, t.lastOut = in, out
	start := t.start.Add(time.Duration(t.bucketIndex) * time.Second)
	t.bucketIndex++
	if di > 0 {
		t.buckets = append(t.buckets, Bucket{
			NodeID: t.stats.NodeID, Session: t.stats.Session, Start: start,
			Direction: "up", Bytes: di, RTTms: t.stats.RTTms, Loss: t.stats.Loss,
		})
	}
	if do > 0 {
		t.buckets = append(t.buckets, Bucket{
			NodeID: t.stats.NodeID, Session: t.stats.Session, Start: start,
			Direction: "down", Bytes: do, RTTms: t.stats.RTTms, Loss: t.stats.Loss,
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
	t.stats.End = time.Now()
	t.stats.DurationMS = t.stats.End.Sub(t.stats.Start).Milliseconds()
	t.stats.BytesIn = t.in.Load()
	t.stats.BytesOut = t.out.Load()
	t.stats.CloseReason = reason
	t.sink.Write(Batch{Stats: []Stats{t.stats}, Buckets: append([]Bucket(nil), t.buckets...)})
	t.buckets = nil
}
