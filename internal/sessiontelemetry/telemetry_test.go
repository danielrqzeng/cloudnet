package sessiontelemetry

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestHistogramPercentiles(t *testing.T) {
	var h Histogram
	for _, ms := range []float64{0.3, 0.4, 1.2, 8, 90} {
		h.Add(ms)
	}
	if h.Total() != 5 {
		t.Fatalf("total = %d", h.Total())
	}
	p50, p75, p90, p99 := h.Percentiles()
	if p50 != 2 || p75 != 10 || p90 != 100 || p99 != 100 {
		t.Fatalf("percentiles = %v %v %v %v", p50, p75, p90, p99)
	}
	var empty Histogram
	if empty.Percentile(0.5) != 0 {
		t.Fatal("empty histogram should report zero")
	}
}

func TestRecorderPersistsDirectionAndMergesReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.db")
	st, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rec := NewRecorderForNode(st, 200, func() time.Time { return time.Unix(100, 0) })
	rec.Begin(Record{SessionID: 7, NodeID: 200, Direction: DirectionOut, GatewayNodeID: 200, TargetNodeID: 201, Protocol: "tcp", Start: 90, Nodes: []uint32{200, 201}})
	rec.AddLatency(7, DirectionOut, 2)
	rec.AddTraffic(7, DirectionOut, 3, 300)
	rec.MergeReport(Report{SessionID: 7, Nodes: []uint32{200, 100, 201}})
	rec.Finish(7, DirectionOut, 95, nil, 0, 0)
	if err := rec.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.Get(context.Background(), 200, 7, DirectionOut)
	if err != nil || !ok {
		t.Fatalf("get ok=%v err=%v", ok, err)
	}
	if got.Start != 90 || got.End != 95 || got.Packets != 3 || got.Bytes != 300 || got.TargetNodeID != 201 {
		t.Fatalf("record = %+v", got)
	}
	if len(got.Nodes) != 3 || got.Nodes[0] != 201 || got.Nodes[1] != 100 || got.Nodes[2] != 200 {
		t.Fatalf("nodes = %v", got.Nodes)
	}
	if p50, _, _, _ := got.Latency.Percentiles(); p50 != 2 {
		t.Fatalf("p50 = %v", p50)
	}
	if len(got.Samples) == 0 || got.Samples[len(got.Samples)-1].Bytes != 300 {
		t.Fatalf("samples = %+v", got.Samples)
	}
}

func TestRecorderRenameAllDirections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.db")
	st, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rec := NewRecorderForNode(st, 200, func() time.Time { return time.Unix(200, 0) })
	rec.Begin(Record{SessionID: 11, NodeID: 200, Direction: DirectionIn, Protocol: "tcp"})
	rec.Begin(Record{SessionID: 11, NodeID: 200, Direction: DirectionOut, Protocol: "tcp"})
	rec.AddLatency(11, DirectionIn, 3)
	rec.AddTraffic(11, DirectionIn, 4, 400)
	rec.AddTraffic(11, DirectionOut, 2, 200)
	if err := rec.Rename(11, 9001); err != nil {
		t.Fatal(err)
	}
	rec.Finish(11, DirectionIn, 210, nil, 0, 0)
	rec.Finish(11, DirectionOut, 210, nil, 0, 0)
	if err := rec.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.Get(context.Background(), 200, 9001, DirectionIn)
	if err != nil || !ok || got.SessionID != 9001 || got.Packets != 4 || got.Bytes != 400 {
		t.Fatalf("in record = %+v ok=%v err=%v", got, ok, err)
	}
	out, ok, err := st.Get(context.Background(), 200, 9001, DirectionOut)
	if err != nil || !ok || out.Packets != 2 || out.Bytes != 200 {
		t.Fatalf("out record = %+v ok=%v err=%v", out, ok, err)
	}
	if _, ok, _ := st.Get(context.Background(), 200, 11, DirectionIn); ok {
		t.Fatal("provisional id should not be persisted")
	}
}

func TestRecorderSamplesAccumulateAndFinish(t *testing.T) {
	now := time.Unix(300, 0)
	rec := NewRecorder(nil, func() time.Time { return now })
	rec.Begin(Record{SessionID: 5, NodeID: 1, Direction: DirectionIn, Protocol: "udp"})
	rec.AddTraffic(5, DirectionIn, 2, 100)
	now = now.Add(5 * time.Second)
	if err := rec.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	rec.AddTraffic(5, DirectionIn, 1, 40)
	now = now.Add(5 * time.Second)
	rec.Finish(5, DirectionIn, now.Unix(), nil, 0, 0)
	if err := rec.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, ok := rec.Get(5, DirectionIn)
	if !ok || got.Packets != 3 || got.Bytes != 140 {
		t.Fatalf("record = %+v ok=%v", got, ok)
	}
	if len(got.Samples) < 2 || got.Samples[0].Bytes != 100 || got.Samples[len(got.Samples)-1].Bytes != 40 {
		t.Fatalf("samples = %+v", got.Samples)
	}
}

func TestRecorderFillsZeroSamplesForIdleIntervals(t *testing.T) {
	now := time.Unix(400, 0)
	rec := NewRecorder(nil, func() time.Time { return now })
	rec.Begin(Record{SessionID: 6, NodeID: 1, Direction: DirectionIn, Protocol: "tcp"})
	now = now.Add(16 * time.Second)
	if err := rec.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, ok := rec.Get(6, DirectionIn)
	if !ok {
		t.Fatal("record missing")
	}
	if len(got.Samples) != 3 {
		t.Fatalf("samples = %+v, want 3 intervals", got.Samples)
	}
	for i, s := range got.Samples {
		if s.Bytes != 0 || s.Packets != 0 {
			t.Fatalf("sample[%d] = %+v, want zero traffic", i, s)
		}
	}
}

func TestRecorderLateReportRebuildsFromLocalStore(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Unix(400, 0)
	rec := NewRecorderForNode(st, 200, func() time.Time { return now })
	rec.Begin(Record{SessionID: 8, NodeID: 200, Direction: DirectionOut, GatewayNodeID: 200, TargetNodeID: 201, Protocol: "tcp", Start: 390, Nodes: []uint32{200, 201}})
	rec.AddTraffic(8, DirectionOut, 1, 50)
	rec.Finish(8, DirectionOut, 395, nil, 0, 0)
	if err := rec.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := rec.List(); len(got) != 1 {
		t.Fatalf("pending = %+v", got)
	}
	if err := rec.MarkPublished(context.Background(), Record{SessionID: 8, Direction: DirectionOut, Revision: 1}); err != nil {
		t.Fatal(err)
	}
	rec.MergeReport(Report{SessionID: 8, Nodes: []uint32{200, 300, 201}})
	got, ok := rec.Get(8, DirectionOut)
	if !ok || len(got.Nodes) != 3 || got.TargetNodeID != 201 || got.Revision < 2 {
		t.Fatalf("rebuilt = %+v ok=%v", got, ok)
	}
	pending, err := rec.Pending(context.Background(), 10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending = %+v err=%v", pending, err)
	}
}
