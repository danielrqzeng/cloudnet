package mgr

import (
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/controlstore"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
)

// telemetryNodeToken registers a node and returns its node API key.
func telemetryNodeToken(t *testing.T, cs *controlstore.Store, index uint32) string {
	t.Helper()
	id := fmt.Sprintf("node-%d", index)
	if err := cs.UpsertNode(t.Context(), model.NodeRegistration{ID: id, Index: index, Type: "embed"}, "cc"); err != nil {
		t.Fatal(err)
	}
	token, err := cs.IssueToken(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestTelemetryReportRequiresMatchingNodeID(t *testing.T) {
	s, cs, _, ts := controlTestServer(t)
	st, err := sessiontelemetry.OpenStore(filepath.Join(t.TempDir(), "telemetry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s.SetTelemetry(st)
	token := telemetryNodeToken(t, cs, 200)
	// Another node exists in the registry; a payload claiming its index must
	// not be accepted on the strength of the caller's token.
	if err := cs.UpsertNode(t.Context(), model.NodeRegistration{ID: "node-201", Index: 201, Type: "embed"}, "cc"); err != nil {
		t.Fatal(err)
	}

	rec := sessiontelemetry.Record{
		SessionID: 9, NodeID: 201, Direction: sessiontelemetry.DirectionIn,
		GatewayNodeID: 200, TargetNodeID: 201, Protocol: "tcp", Start: 1, End: 2,
	}
	resp := doAPI(t, ts.URL+"/cloudnet/node/api/v1/session-telemetry/report", token, rec)
	env := readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusBadRequest || env.Code != http.StatusBadRequest {
		t.Fatalf("mismatched node_id = %d code=%d, want 400 envelope", resp.StatusCode, env.Code)
	}
	if _, ok, err := st.Get(t.Context(), 201, rec.SessionID, rec.Direction); err != nil || ok {
		t.Fatalf("mismatched record stored: ok=%v err=%v", ok, err)
	}
	if _, ok, err := st.Get(t.Context(), 200, rec.SessionID, rec.Direction); err != nil || ok {
		t.Fatalf("mismatched record stored under key index: ok=%v err=%v", ok, err)
	}

	rec.NodeID = 200
	resp = doAPI(t, ts.URL+"/cloudnet/node/api/v1/session-telemetry/report", token, rec)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("matching node_id status = %d", resp.StatusCode)
	}
	env = readAPIEnvelope(t, resp)
	if env.Code != 0 {
		t.Fatalf("matching node_id code = %d: %s", env.Code, env.Msg)
	}
	got, ok, err := st.Get(t.Context(), 200, rec.SessionID, rec.Direction)
	if err != nil || !ok || got.SessionID != rec.SessionID || got.End != rec.End {
		t.Fatalf("matching record = %+v ok=%v err=%v", got, ok, err)
	}
}

func TestTelemetryReportAuthEnvelopesEchoRequestID(t *testing.T) {
	s, cs, _, ts := controlTestServer(t)
	st, err := sessiontelemetry.OpenStore(filepath.Join(t.TempDir(), "telemetry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s.SetTelemetry(st)
	token := telemetryNodeToken(t, cs, 200)
	rec := sessiontelemetry.Record{
		SessionID: 7, NodeID: 200, Direction: sessiontelemetry.DirectionIn,
		GatewayNodeID: 200, TargetNodeID: 201, Protocol: "tcp", Start: 1, End: 2,
	}

	for _, tc := range []struct {
		name  string
		token string
		id    string
	}{
		{"missing", "", "rid-telemetry-missing"},
		{"invalid", "not-a-node-key", "rid-telemetry-invalid"},
	} {
		resp := doAPIWithRequestID(t, ts.URL+"/cloudnet/node/api/v1/session-telemetry/report", tc.token, tc.id, rec)
		env := readAPIEnvelope(t, resp)
		if resp.StatusCode != http.StatusUnauthorized || env.Code != http.StatusUnauthorized {
			t.Fatalf("%s key = %d code=%d, want 401 envelope", tc.name, resp.StatusCode, env.Code)
		}
		if env.RequestID != tc.id {
			t.Fatalf("%s key request_id = %q, want %q", tc.name, env.RequestID, tc.id)
		}
		if string(env.Data) != "{}" || env.Msg == "" {
			t.Fatalf("%s key envelope = %+v", tc.name, env)
		}
	}
	if recs, err := st.Pending(t.Context(), 10); err != nil || len(recs) != 0 {
		t.Fatalf("anonymous report stored records: %+v err=%v", recs, err)
	}

	// No telemetry store configured is a server-side error, still enveloped.
	s.SetTelemetry(nil)
	resp := doAPIWithRequestID(t, ts.URL+"/cloudnet/node/api/v1/session-telemetry/report",
		token, "rid-telemetry-no-store", rec)
	env := readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusServiceUnavailable || env.Code != http.StatusServiceUnavailable {
		t.Fatalf("no telemetry store = %d code=%d, want 503 envelope", resp.StatusCode, env.Code)
	}
	if env.RequestID != "rid-telemetry-no-store" {
		t.Fatalf("no telemetry store request_id = %q", env.RequestID)
	}
}
