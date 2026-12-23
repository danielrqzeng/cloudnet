package mgr

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
)

func TestSessionNodesAPI(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	st, err := sessiontelemetry.OpenStore(filepath.Join(t.TempDir(), "telemetry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s.SetTelemetry(st)

	ctx := context.Background()
	for _, n := range []model.NodeRegistration{
		{ID: "embed-http-445", Index: 200, Type: "embed"},
		{ID: "embed-endpoint", Index: 201, Type: "embed"},
	} {
		if err := s.store.PutNode(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	base := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC).Unix()
	for _, rec := range []sessiontelemetry.Record{
		{SessionID: 1, NodeID: 201, Direction: sessiontelemetry.DirectionIn, GatewayNodeID: 200, TargetNodeID: 201, Protocol: "tcp", Start: base + 10, End: base + 20, Nodes: []uint32{200, 300, 201}},
		{SessionID: 1, NodeID: 200, Direction: sessiontelemetry.DirectionOut, GatewayNodeID: 200, TargetNodeID: 201, Protocol: "tcp", Start: base + 10, End: base + 20, Nodes: []uint32{201, 300, 200}},
		{SessionID: 2, NodeID: 200, Direction: sessiontelemetry.DirectionIn, GatewayNodeID: 200, TargetNodeID: 201, Protocol: "tcp", Start: base + 30, End: 0, Nodes: []uint32{200, 300, 201}},
		{SessionID: 3, NodeID: 202, Direction: sessiontelemetry.DirectionIn, GatewayNodeID: 202, TargetNodeID: 202, Protocol: "tcp", Start: base + 40, End: base + 50, Nodes: []uint32{202}},
	} {
		if err := st.Put(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}

	apiBase := ts.URL + "/cloudnet/mgr/api/v1/sessions/nodes"
	resp := doAPI(t, apiBase, "", map[string]any{"day": "2026-12-20", "hour": 12, "timezone": "UTC"})
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var out struct {
		Timezone string `json:"timezone"`
		Day      string `json:"day"`
		Hour     *int   `json:"hour"`
		Rows     []struct {
			NodeID    uint32 `json:"node_id"`
			NodeLabel string `json:"node_label"`
			Created   uint64 `json:"created"`
			Handled   uint64 `json:"handled"`
		} `json:"rows"`
	}
	decodeAPIData(t, resp, &out)
	if out.Timezone != "UTC" || out.Day != "2026-12-20" || out.Hour == nil || *out.Hour != 12 || len(out.Rows) != 3 {
		t.Fatalf("out = %+v", out)
	}
	if out.Rows[0].NodeID != 200 || out.Rows[0].NodeLabel != "embed-http-445" || out.Rows[0].Created != 1 {
		t.Fatalf("row0 = %+v", out.Rows[0])
	}
	if out.Rows[1].NodeID != 201 || out.Rows[1].NodeLabel != "embed-endpoint" || out.Rows[1].Handled != 1 {
		t.Fatalf("row1 = %+v", out.Rows[1])
	}
	if out.Rows[2].NodeID != 202 || out.Rows[2].NodeLabel != "202" || out.Rows[2].Created != 1 || out.Rows[2].Handled != 1 {
		t.Fatalf("unregistered fallback row = %+v", out.Rows[2])
	}

	for _, query := range []map[string]any{{}, {"day": "2026-12-20", "hour": 24}, {"day": "bad"}} {
		r := doAPI(t, apiBase, "", query)
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("query %v status = %d, want 400", query, r.StatusCode)
		}
	}
	allDay := doAPI(t, apiBase, "", map[string]any{"day": "2026-12-20", "timezone": "UTC"})
	var dayOut struct {
		Hour *int `json:"hour"`
	}
	decodeAPIData(t, allDay, &dayOut)
	if dayOut.Hour != nil {
		t.Fatalf("hour should be omitted for all-day: %+v", dayOut)
	}
}

func TestSessionNodesWithoutStore(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/sessions/nodes", "", map[string]any{"day": "2026-12-20"})
	if resp.StatusCode != http.StatusServiceUnavailable {
		resp.Body.Close()
		t.Fatalf("status = %d", resp.StatusCode)
	}
	resp.Body.Close()
}
