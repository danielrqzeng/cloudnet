package session

import (
	"testing"
	"time"
)

func TestTrackerBuckets(t *testing.T) {
	sink := NewMemorySink()
	tr := NewTracker(Stats{
		Session: 1,
		NodeID:  1,
		SrcNode: 1,
		DstNode: 2,
		Port:    9,
		Scheme:  "tcp",
	}, sink)
	tr.AddIn(100)
	tr.AddOut(50)
	tr.Stop("eof")

	select {
	case batch := <-sink.Batches:
		if len(batch.Stats) != 1 {
			t.Fatalf("stats %d", len(batch.Stats))
		}
		if batch.Stats[0].BytesIn != 100 || batch.Stats[0].BytesOut != 50 {
			t.Fatalf("stats %+v", batch.Stats[0])
		}
		if len(batch.Buckets) != 2 {
			t.Fatalf("buckets %+v", batch.Buckets)
		}
		if batch.Buckets[0].Direction != "up" || batch.Buckets[1].Direction != "down" {
			t.Fatalf("directions %+v", batch.Buckets)
		}
	case <-time.After(time.Second):
		t.Fatal("no batch")
	}
}

func TestTrackerUDPStats(t *testing.T) {
	sink := NewMemorySink()
	tr := NewTracker(Stats{
		Session: 2,
		NodeID:  1,
		SrcNode: 1,
		DstNode: 2,
		Port:    9,
		Scheme:  "udp",
	}, sink)
	tr.AddIn(100)
	tr.AddOut(80)
	tr.AddUpPacket()
	tr.AddUpPacket()
	tr.SetUpStats(1, 0, 5)
	now := time.Now().UnixMilli()
	tr.AddDownPacket(1, now-20)
	tr.AddDownPacket(3, now-10)
	tr.Stop("eof")

	select {
	case batch := <-sink.Batches:
		var down, up *Bucket
		for i := range batch.Buckets {
			switch batch.Buckets[i].Direction {
			case "down":
				down = &batch.Buckets[i]
			case "up":
				up = &batch.Buckets[i]
			}
		}
		if down == nil || up == nil {
			t.Fatalf("missing buckets: %+v", batch.Buckets)
		}
		if down.Packets != 2 || down.SeqGap != 1 {
			t.Fatalf("down bucket %+v", *down)
		}
		if up.Packets != 2 || up.SeqGap != 1 {
			t.Fatalf("up bucket %+v", *up)
		}
	case <-time.After(time.Second):
		t.Fatal("no batch")
	}
}

func TestTrackerUsesClock(t *testing.T) {
	fixed := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	sink := NewMemorySink()
	tr := NewTrackerWithClock(Stats{
		Session: 1,
		NodeID:  1,
	}, sink, func() time.Time { return fixed })
	tr.Stop("eof")
	select {
	case batch := <-sink.Batches:
		if len(batch.Stats) != 1 {
			t.Fatalf("stats %+v", batch.Stats)
		}
		if !batch.Stats[0].Start.Equal(fixed) || !batch.Stats[0].End.Equal(fixed) {
			t.Fatalf("start/end %v/%v", batch.Stats[0].Start, batch.Stats[0].End)
		}
	case <-time.After(time.Second):
		t.Fatal("no batch")
	}
}

func TestTrackerDurationUsesMonotonicClock(t *testing.T) {
	wall := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	sink := NewMemorySink()
	tr := NewTrackerWithClock(Stats{
		Session: 1,
		NodeID:  1,
	}, sink, func() time.Time { return wall })
	time.Sleep(5 * time.Millisecond)
	wall = wall.Add(time.Hour) // 模拟一次 NTP 校正
	tr.Stop("eof")
	select {
	case batch := <-sink.Batches:
		if batch.Stats[0].DurationMS <= 0 || batch.Stats[0].DurationMS > 1000 {
			t.Fatalf("duration = %dms", batch.Stats[0].DurationMS)
		}
	case <-time.After(time.Second):
		t.Fatal("no batch")
	}
}
