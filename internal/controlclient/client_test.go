package controlclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
	"github.com/danielrqzeng/cloudnet/internal/controlproto"
	"github.com/danielrqzeng/cloudnet/internal/controlstore"
	"github.com/danielrqzeng/cloudnet/internal/model"
)

func writeTestAPIResponse(t *testing.T, w http.ResponseWriter, requestID string, status, code int, msg string, data any) {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Errorf("marshal response data: %v", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(api.Response{
		Code: code, Msg: msg, RequestID: requestID, Time: time.Now().UnixMilli(), Data: raw,
	})
}

func TestNotifyWakesSyncLoop(t *testing.T) {
	var calls atomic.Int32
	received := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/cloudnet/node/api/v1/sync" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q", got)
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
			return
		}
		var req controlproto.SyncRequest
		env, err := api.DecodeRequest(raw, &req)
		if err != nil {
			t.Errorf("request is not a valid envelope: %v", err)
			return
		}
		if calls.Load() == 0 && (req.Node == nil || req.Node.ID != "embed-1") {
			t.Errorf("first sync node registration = %+v", req.Node)
		}
		calls.Add(1)
		received <- struct{}{}
		writeTestAPIResponse(t, w, env.RequestID, http.StatusOK, 0, "", controlproto.SyncResponse{SyncAfterSeconds: 3600})
	}))
	defer srv.Close()

	c := New(Config{
		BaseURL:      srv.URL,
		Token:        "test-token",
		Node:         model.NodeRegistration{ID: "embed-1", Index: 1},
		SyncInterval: time.Hour,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = c.Run(ctx) }()

	select {
	case <-received:
	case <-time.After(2 * time.Second):
		t.Fatal("initial sync did not happen")
	}
	start := time.Now()
	c.Notify()
	select {
	case <-received:
	case <-time.After(2 * time.Second):
		t.Fatal("notify did not wake the sync loop")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("notify wake took %s", time.Since(start))
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("sync calls = %d, want 2", got)
	}
}

func TestEmbedSyncFetchesProxyPeers(t *testing.T) {
	var syncCalls, peerCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
			return
		}
		var env api.Request
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Errorf("decode envelope: %v", err)
			return
		}
		switch r.URL.Path {
		case "/cloudnet/node/api/v1/sync":
			syncCalls.Add(1)
			writeTestAPIResponse(t, w, env.RequestID, http.StatusOK, 0, "", controlproto.SyncResponse{SyncAfterSeconds: 3600})
		case "/cloudnet/node/api/v1/proxy-peers":
			peerCalls.Add(1)
			writeTestAPIResponse(t, w, env.RequestID, http.StatusOK, 0, "", controlproto.ProxyPeersResponse{
				Nodes: []model.NodeRegistration{{
					ID: "proxy-300", Index: 300, Type: "proxy",
					Inner: model.Inner{Scheme: "quic", InternalAddr: "10.0.0.3:18020"},
				}},
			})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(Config{
		BaseURL: srv.URL,
		Token:   "embed-token",
		Node:    model.NodeRegistration{ID: "embed-1", Index: 1, Type: "embed"},
	})
	if _, err := c.syncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := syncCalls.Load(); got != 1 {
		t.Fatalf("sync calls = %d", got)
	}
	if got := peerCalls.Load(); got != 1 {
		t.Fatalf("proxy-peer calls = %d", got)
	}
	nodes := c.Nodes()
	if len(nodes) != 1 || nodes[0].Index != 300 {
		t.Fatalf("proxy peers = %+v", nodes)
	}
}

func TestUploadStatsUsesEnvelopeAndAcks(t *testing.T) {
	st, err := controlstore.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.EnqueueStat(t.Context(), controlproto.StatRow{
		ID: "stat-1", Kind: "traffic", Bucket: 100, Direction: "in", FromNode: 1, ToNode: 2, Packets: 3, Bytes: 30,
	}); err != nil {
		t.Fatal(err)
	}

	var seen controlproto.StatsRequest
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/cloudnet/node/api/v1/stats" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		auth = r.Header.Get("Authorization")
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
			return
		}
		env, err := api.DecodeRequest(raw, &seen)
		if err != nil {
			t.Errorf("stats request is not a valid envelope: %v", err)
			return
		}
		writeTestAPIResponse(t, w, env.RequestID, http.StatusOK, 0, "", controlproto.StatsResponse{Accepted: len(seen.Rows)})
	}))
	defer srv.Close()

	c := New(Config{
		BaseURL: srv.URL,
		Token:   "node-api-key",
		Node:    model.NodeRegistration{ID: "embed-1", Index: 1},
		Outbox:  st,
	})
	if err := c.uploadStats(t.Context()); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer node-api-key" {
		t.Fatalf("Authorization = %q", auth)
	}
	if len(seen.Rows) != 1 || seen.Rows[0].ID != "stat-1" || seen.Rows[0].Bytes != 30 {
		t.Fatalf("stats rows = %+v", seen.Rows)
	}
	pending, err := st.PendingStats(t.Context(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("pending stats after ack = %+v", pending)
	}
}

func TestSyncErrorPreservesHTTPStatusAndServerMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req controlproto.SyncRequest
		env, err := api.DecodeRequest(raw, &req)
		if err != nil {
			t.Errorf("request envelope: %v", err)
			return
		}
		writeTestAPIResponse(t, w, env.RequestID, http.StatusUnauthorized, http.StatusUnauthorized, "node key was revoked", map[string]any{})
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, Token: "revoked", Node: model.NodeRegistration{ID: "embed-1", Index: 1}})
	_, err := c.syncOnce(t.Context())
	if err == nil {
		t.Fatal("sync succeeded, want error")
	}
	var he httpError
	if !errors.As(err, &he) || he.status != http.StatusUnauthorized {
		t.Fatalf("error = %v, want httpError status 401", err)
	}
	if !strings.Contains(err.Error(), "node key was revoked") {
		t.Fatalf("error %q does not carry server msg", err)
	}
}

func TestSyncErrorPreservesPlainHTTPErrorMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream gateway down", http.StatusBadGateway)
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, Token: "node-key", Node: model.NodeRegistration{ID: "embed-1", Index: 1}})
	_, err := c.syncOnce(t.Context())
	if err == nil {
		t.Fatal("sync succeeded, want error")
	}
	var he httpError
	if !errors.As(err, &he) || he.status != http.StatusBadGateway {
		t.Fatalf("error = %v, want httpError status 502", err)
	}
	if !strings.Contains(err.Error(), "upstream gateway down") {
		t.Fatalf("error %q does not carry HTTP body", err)
	}
}

func TestSyncNonZeroEnvelopeCodeReturnsAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req controlproto.SyncRequest
		env, err := api.DecodeRequest(raw, &req)
		if err != nil {
			t.Errorf("request envelope: %v", err)
			return
		}
		writeTestAPIResponse(t, w, env.RequestID, http.StatusOK, http.StatusBadRequest, "bad sync payload", map[string]any{})
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, Token: "node-key", Node: model.NodeRegistration{ID: "embed-1", Index: 1}})
	_, err := c.syncOnce(t.Context())
	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadRequest || apiErr.Msg != "bad sync payload" {
		t.Fatalf("error = %v, want *api.Error with code and msg", err)
	}
}

func TestSyncResponseRequiresEnvelopeMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":0,"data":{"sync_after_seconds":1}}`)
	}))
	defer srv.Close()

	c := New(Config{BaseURL: srv.URL, Token: "node-key", Node: model.NodeRegistration{ID: "embed-1", Index: 1}})
	_, err := c.syncOnce(t.Context())
	if err == nil || !strings.Contains(err.Error(), "request_id is required") {
		t.Fatalf("error = %v, want envelope metadata validation", err)
	}
}
