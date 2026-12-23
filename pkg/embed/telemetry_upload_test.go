package embed

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
)

func TestUploadTelemetryRecordUsesEnvelopeAndNodeKey(t *testing.T) {
	store, err := sessiontelemetry.OpenStore(filepath.Join(t.TempDir(), "telemetry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	rec := sessiontelemetry.Record{
		SessionID: 9, NodeID: 7, Direction: sessiontelemetry.DirectionOut,
		Start: 100, End: 130, Nodes: []uint32{7},
	}
	if err := store.PutLocal(t.Context(), rec); err != nil {
		t.Fatal(err)
	}

	var got sessiontelemetry.Record
	var gotMethod, gotPath, gotAuth, gotRequestID string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read telemetry body: %v", err)
			return
		}
		env, err := api.DecodeRequest(raw, &got)
		if err != nil {
			t.Errorf("telemetry request is not a valid envelope: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotRequestID = env.RequestID
		data, _ := json.Marshal(map[string]any{"ok": true})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.Response{
			Code: 0, Msg: "", RequestID: env.RequestID, Time: time.Now().UnixMilli(), Data: data,
		})
	}))
	defer ts.Close()

	n := &Node{controlToken: "node-api-key"}
	if !n.uploadTelemetryRecord(context.Background(), ts.Client(), telemetryReportURL(ts.URL), rec) {
		t.Fatal("uploadTelemetryRecord reported failure")
	}
	if gotMethod != http.MethodPost || gotPath != "/cloudnet/node/api/v1/session-telemetry/report" {
		t.Fatalf("telemetry request = %s %s", gotMethod, gotPath)
	}
	if gotAuth != "Bearer node-api-key" {
		t.Fatalf("telemetry Authorization = %q", gotAuth)
	}
	if gotRequestID == "" || got.SessionID != 9 || got.NodeID != 7 || got.Direction != sessiontelemetry.DirectionOut {
		t.Fatalf("telemetry envelope request = %+v (request_id=%q)", got, gotRequestID)
	}
}

func TestUploadTelemetryRecordRejectsResponseWithoutEnvelopeMetadata(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":0,"data":{"ok":true}}`)
	}))
	defer ts.Close()

	n := &Node{controlToken: "node-api-key"}
	rec := sessiontelemetry.Record{SessionID: 9, NodeID: 7, Direction: sessiontelemetry.DirectionOut, Start: 100, End: 130}
	if n.uploadTelemetryRecord(context.Background(), ts.Client(), telemetryReportURL(ts.URL), rec) {
		t.Fatal("uploadTelemetryRecord accepted an envelope without request_id/time")
	}
}
