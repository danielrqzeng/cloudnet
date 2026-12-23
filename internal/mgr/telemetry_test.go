package mgr

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
)

func TestTelemetryIngestListAndDetail(t *testing.T) {
	s, cs, _, ts := controlTestServer(t)
	st, err := sessiontelemetry.OpenStore(filepath.Join(t.TempDir(), "telemetry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s.SetTelemetry(st)

	for _, rec := range []sessiontelemetry.Record{
		{SessionID: 42, NodeID: 201, Direction: sessiontelemetry.DirectionIn, GatewayNodeID: 200, TargetNodeID: 201, Protocol: "tcp", CapabilityID: "web", Port: 8445, Remote: "127.0.0.1:5555", Start: 100, End: 110, Nodes: []uint32{200, 300, 201}, Packets: 2, Bytes: 20, Latency: sessiontelemetry.NewHistogram(), Samples: []sessiontelemetry.TrafficSample{{At: 105, Packets: 2, Bytes: 20}}},
		{SessionID: 42, NodeID: 200, Direction: sessiontelemetry.DirectionOut, GatewayNodeID: 200, TargetNodeID: 201, Protocol: "tcp", CapabilityID: "web", Port: 8445, Remote: "127.0.0.1:5555", Start: 100, End: 112, Nodes: []uint32{201, 300, 200}, Packets: 1, Bytes: 10, Latency: sessiontelemetry.NewHistogram()},
	} {
		resp := doAPI(t, ts.URL+"/cloudnet/node/api/v1/session-telemetry/report", telemetryNodeToken(t, cs, rec.NodeID), rec)
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			t.Fatalf("ingest status %d", resp.StatusCode)
		}
		env := readAPIEnvelope(t, resp)
		if env.Code != 0 {
			t.Fatalf("ingest code %d: %s", env.Code, env.Msg)
		}
	}

	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/sessions/list", "", map[string]any{"limit": 10})
	env := readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusOK || env.Code != 0 {
		t.Fatalf("list status %d code=%d msg=%s", resp.StatusCode, env.Code, env.Msg)
	}
	var listJSON map[string]json.RawMessage
	if err := json.Unmarshal(env.Data, &listJSON); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(listJSON["sessions"]), `"session_id":"42"`) {
		t.Fatalf("session_id must be a JSON string: %s", listJSON["sessions"])
	}
	var out struct {
		Sessions []sessionSummary `json:"sessions"`
	}
	if err := json.Unmarshal(listJSON["sessions"], &out.Sessions); err != nil {
		t.Fatal(err)
	}
	if len(out.Sessions) != 1 {
		t.Fatalf("sessions = %+v", out.Sessions)
	}
	got := out.Sessions[0]
	if got.SessionID != 42 || got.Start != 100 || got.End != 112 || got.DurationMs != 12000 ||
		!got.InPresent || !got.OutPresent || got.RecordCount != 2 || got.InBytes != 20 || got.OutBytes != 10 ||
		len(got.Nodes) != 3 || got.Nodes[0] != 200 || got.Nodes[2] != 201 {
		t.Fatalf("summary = %+v", got)
	}

	for _, query := range []map[string]any{
		{"node": "201"},
		{"protocol": "tcp"},
		{"since": "100", "until": "101"},
		{"q": "4"},
	} {
		r := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/sessions/list", "", query)
		var gotList struct {
			Sessions []sessionSummary `json:"sessions"`
		}
		decodeAPIData(t, r, &gotList)
		if len(gotList.Sessions) != 1 {
			t.Fatalf("query %v sessions = %+v", query, gotList.Sessions)
		}
	}

	resp2 := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/sessions/get", "", map[string]string{"session_id": "42"})
	if resp2.StatusCode != http.StatusOK {
		resp2.Body.Close()
		t.Fatalf("detail status %d", resp2.StatusCode)
	}
	var detail struct {
		Session sessionSummary               `json:"session"`
		Records []map[string]json.RawMessage `json:"records"`
	}
	decodeAPIData(t, resp2, &detail)
	if detail.Session.SessionID != 42 || len(detail.Records) != 2 {
		t.Fatalf("detail = %+v", detail)
	}
	if string(detail.Records[0]["direction"]) != `"in"` || string(detail.Records[0]["session_id"]) != `"42"` {
		t.Fatalf("record0 = %+v", detail.Records[0])
	}
	if _, ok := detail.Records[0]["p50"]; !ok {
		t.Fatalf("record missing p50: %+v", detail.Records[0])
	}
}

func TestTelemetryRejectsInvalidDirectionRecord(t *testing.T) {
	s, cs, _, ts := controlTestServer(t)
	st, err := sessiontelemetry.OpenStore(filepath.Join(t.TempDir(), "telemetry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s.SetTelemetry(st)
	token := telemetryNodeToken(t, cs, 200)

	for _, rec := range []sessiontelemetry.Record{
		{SessionID: 1, NodeID: 200, Direction: "", End: 5},
		{SessionID: 1, NodeID: 200, Direction: "in", End: 0},
	} {
		resp := doAPI(t, ts.URL+"/cloudnet/node/api/v1/session-telemetry/report", token, rec)
		if resp.StatusCode != http.StatusBadRequest {
			resp.Body.Close()
			t.Fatalf("status = %d, want 400", resp.StatusCode)
		}
		env := readAPIEnvelope(t, resp)
		if env.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", env.Code)
		}
	}
}

func TestTelemetryLargeSessionIDUsesString(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	st, err := sessiontelemetry.OpenStore(filepath.Join(t.TempDir(), "telemetry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s.SetTelemetry(st)
	id := uint64(1<<53) + 7
	if err := st.Put(t.Context(), sessiontelemetry.Record{
		SessionID: id, NodeID: 200, Direction: sessiontelemetry.DirectionIn,
		GatewayNodeID: 200, TargetNodeID: 201, Protocol: "tcp", Start: 10, End: 20,
		Nodes: []uint32{200, 201},
	}); err != nil {
		t.Fatal(err)
	}
	for _, req := range []struct {
		name string
		path string
		data map[string]string
	}{
		{"list", "sessions/list", map[string]string{"q": jsonNumber(id)}},
		{"get", "sessions/get", map[string]string{"session_id": jsonNumber(id)}},
	} {
		resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/"+req.path, "", req.data)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status %d", req.name, resp.StatusCode)
		}
		if !strings.Contains(string(body), `"session_id":"`+jsonNumber(id)+`"`) {
			t.Fatalf("%s body = %s", req.name, body)
		}
	}
}

func jsonNumber(n uint64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
