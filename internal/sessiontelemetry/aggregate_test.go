package sessiontelemetry

import (
	"context"
	"path/filepath"
	"testing"
)

func TestStoreAggregateNodesDeduplicatesDirections(t *testing.T) {
	ctx := context.Background()
	st, err := OpenStore(filepath.Join(t.TempDir(), "telemetry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	recs := []Record{
		{SessionID: 1, NodeID: 201, Direction: DirectionIn, GatewayNodeID: 200, TargetNodeID: 201, Start: 100, End: 110, Nodes: []uint32{200, 300, 201}},
		{SessionID: 1, NodeID: 200, Direction: DirectionOut, GatewayNodeID: 200, TargetNodeID: 201, Start: 100, End: 110, Nodes: []uint32{201, 300, 200}},
		{SessionID: 2, NodeID: 201, Direction: DirectionIn, GatewayNodeID: 200, TargetNodeID: 201, Start: 105, End: 115, Nodes: []uint32{200, 300, 201}},
		{SessionID: 3, NodeID: 200, Direction: DirectionOut, GatewayNodeID: 200, TargetNodeID: 201, Start: 106, End: 116, Nodes: []uint32{201, 300, 200}},
		{SessionID: 4, NodeID: 201, Direction: DirectionIn, GatewayNodeID: 200, TargetNodeID: 201, Start: 100, End: 0, Nodes: []uint32{200, 201}},
		{SessionID: 6, NodeID: 200, Direction: DirectionIn, GatewayNodeID: 200, TargetNodeID: 201, Start: 100, End: 110, Nodes: nil},
		{SessionID: 7, NodeID: 200, Direction: DirectionIn, GatewayNodeID: 200, TargetNodeID: 201, Start: 100, End: 110, Nodes: []uint32{200, 0}},
		{SessionID: 8, NodeID: 201, Direction: DirectionIn, GatewayNodeID: 200, TargetNodeID: 201, Start: 200, End: 210, Nodes: []uint32{200, 201}},
	}
	for _, rec := range recs {
		if err := st.Put(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS session_details(node_id INTEGER, session_id INTEGER, record TEXT, updated_at INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx, `INSERT INTO session_details(node_id,session_id,record,updated_at) VALUES(200,99,'not-json',0)`); err != nil {
		t.Fatal(err)
	}

	got, err := st.AggregateNodes(ctx, 100, 120)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (NodeSessionCount{NodeID: 200, Created: 3}) || got[1] != (NodeSessionCount{NodeID: 201, Handled: 3}) {
		t.Fatalf("aggregate = %+v", got)
	}
	all, err := st.AggregateNodes(ctx, 100, 240)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].Created != 4 || all[1].Handled != 4 {
		t.Fatalf("whole window = %+v", all)
	}
	if empty, err := st.AggregateNodes(ctx, 500, 600); err != nil || len(empty) != 0 {
		t.Fatalf("empty = %+v err=%v", empty, err)
	}
	for i := 0; i < 205; i++ {
		if err := st.Put(ctx, Record{
			SessionID: 1000 + uint64(i), NodeID: 201, Direction: DirectionIn,
			GatewayNodeID: 200, TargetNodeID: 201, Start: 1000, End: 1100,
			Nodes: []uint32{200, 201},
		}); err != nil {
			t.Fatal(err)
		}
	}
	bulk, err := st.AggregateNodes(ctx, 1000, 1100)
	if err != nil {
		t.Fatal(err)
	}
	if len(bulk) != 2 || bulk[0] != (NodeSessionCount{NodeID: 200, Created: 205}) || bulk[1] != (NodeSessionCount{NodeID: 201, Handled: 205}) {
		t.Fatalf("bulk = %+v", bulk)
	}
}
