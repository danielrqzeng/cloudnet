package session

import (
	"testing"
	"time"
)

func TestTrackerBuckets(t *testing.T) {
	sink := NewMemorySink()
	tr := NewTracker(Stats{Session: 1, NodeID: 1, SrcNode: 1, DstNode: 2, Port: 9, Scheme: "tcp"}, sink)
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
	tr := NewTracker(Stats{Session: 2, NodeID: 1, SrcNode: 1, DstNode: 2, Port: 9, Scheme: "udp"}, sink)
	tr.AddIn(100)
	tr.AddOut(80)
	tr.AddUpPacket()
	now := time.Now().UnixMilli()
	tr.AddDownPacket(1, now-20)
	tr.AddDownPacket(3, now-10)
	tr.Stop("eof")

	select {
	case batch := <-sink.Batches:
		var down *Bucket
		for i := range batch.Buckets {
			if batch.Buckets[i].Direction == "down" {
				down = &batch.Buckets[i]
			}
		}
		if down == nil {
			t.Fatalf("no down bucket: %+v", batch.Buckets)
		}
		if down.Packets != 2 || down.SeqGap != 1 {
			t.Fatalf("down bucket %+v", *down)
		}
	case <-time.After(time.Second):
		t.Fatal("no batch")
	}
}
