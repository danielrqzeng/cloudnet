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
