package session

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestSQLiteStore(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	start := time.Now().Add(-time.Minute)
	st := Stats{
		Session:     7,
		NodeID:      1,
		SrcNode:     1,
		DstNode:     2,
		Port:        9000,
		Scheme:      "tcp",
		Scope:       "private",
		Start:       start,
		End:         time.Now(),
		DurationMS:  60000,
		BytesIn:     100,
		BytesOut:    200,
		CloseReason: "eof",
	}
	buckets := []Bucket{
		{
			NodeID:    1,
			Session:   7,
			Start:     start,
			Direction: "up",
			Bytes:     50,
		},
		{
			NodeID:    1,
			Session:   7,
			Start:     start,
			Direction: "down",
			Bytes:     80,
		},
	}
	paths := []PathStat{{
		NodeID:   1,
		Session:  7,
		Addr:     "proxy-a:17000",
		RTTms:    12,
		Primary:  true,
		Switches: 1,
		Updated:  time.Now(),
	}}
	if err := store.Ingest(ctx, Batch{
		Stats:   []Stats{st},
		Buckets: buckets,
		Paths:   paths,
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := store.List(ctx, Filter{Since: start.Add(-time.Second)})
	if err != nil || len(rows) != 1 {
		t.Fatalf("list %v %v", rows, err)
	}
	got, gotBuckets, err := store.Get(ctx, st.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.ID() != st.ID() || len(gotBuckets) != 2 {
		t.Fatalf("got %+v buckets %d", got, len(gotBuckets))
	}
	gotPaths, err := store.Paths(ctx, 7)
	if err != nil || len(gotPaths) != 1 || !gotPaths[0].Primary {
		t.Fatalf("paths %+v err %v", gotPaths, err)
	}
	if err := store.Cleanup(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	rows, _ = store.List(ctx, Filter{})
	if len(rows) != 0 {
		t.Fatalf("cleanup left %d", len(rows))
	}
}
