package mgr

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/drain"
	"github.com/danielrqzeng/cloudnet/internal/model"
)

func TestDrainByIndex(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	kv := configstore.NewMemoryKV()
	s.SetDrain(kv, "/cloudnet")
	ctx := context.Background()
	if err := s.store.PutNode(ctx, model.NodeRegistration{ID: "proxy-300", Index: 300, Type: "proxy"}); err != nil {
		t.Fatal(err)
	}
	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/nodes/drain", s.adminToken, map[string]any{"node": "300", "grace_seconds": 30})
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("status %d", resp.StatusCode)
	}
	var st drain.State
	decodeAPIData(t, resp, &st)
	if st.NodeID != 300 || st.GraceSeconds != 30 {
		t.Fatalf("state %+v", st)
	}
	got, ok, err := drain.Get(ctx, kv, "/cloudnet", 300)
	if err != nil || !ok || got.ExitAt.Sub(got.CloseAt).Seconds() != 30 {
		t.Fatalf("stored %+v ok=%v err=%v", got, ok, err)
	}
}

func TestDrainValidationRejectsMissingNode(t *testing.T) {
	_, ts := authServer(t)
	defer ts.Close()
	for _, path := range []string{"nodes/drain", "nodes/drain-status", "nodes/undrain"} {
		for _, data := range []map[string]any{{}, {"node": ""}, {"node": "   "}} {
			resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/"+path, "admin-token", data)
			env := readAPIEnvelope(t, resp)
			if resp.StatusCode != http.StatusBadRequest || env.Code != http.StatusBadRequest {
				t.Fatalf("%s %v = %d code=%d, want 400", path, data, resp.StatusCode, env.Code)
			}
		}
	}
}

func TestDrainLifecycleAuthAndRoles(t *testing.T) {
	s, ts := authServer(t)
	defer ts.Close()
	if err := s.store.PutNode(context.Background(), model.NodeRegistration{ID: "proxy-300", Index: 300, Type: "proxy"}); err != nil {
		t.Fatal(err)
	}
	viewer := loginClient(t, ts.URL, "viewer", "viewer123")
	operator := loginClient(t, ts.URL, "operator", "operator123")
	base := ts.URL + "/cloudnet/mgr/api/v1/"
	post := func(c *http.Client, path string, data any) *http.Response {
		t.Helper()
		return doAPIWith(t, c, base+path, "", data)
	}

	// Every drain route requires an authenticated principal.
	for _, path := range []string{"nodes/drain", "nodes/drain-status", "nodes/undrain"} {
		resp := doAPI(t, base+path, "", map[string]any{"node": "300"})
		env := readAPIEnvelope(t, resp)
		if resp.StatusCode != http.StatusUnauthorized || env.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous %s = %d code=%d, want 401", path, resp.StatusCode, env.Code)
		}
	}

	// Viewers may read the status but cannot change drain state.
	resp := post(viewer, "nodes/drain-status", map[string]any{"node": "300"})
	env := readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusOK || env.Code != 0 {
		t.Fatalf("viewer drain-status = %d code=%d msg=%s", resp.StatusCode, env.Code, env.Msg)
	}
	var status struct {
		Draining bool `json:"draining"`
	}
	if err := json.Unmarshal(env.Data, &status); err != nil {
		t.Fatal(err)
	}
	if status.Draining {
		t.Fatal("node unexpectedly draining")
	}
	for _, path := range []string{"nodes/drain", "nodes/undrain"} {
		resp := post(viewer, path, map[string]any{"node": "300"})
		env := readAPIEnvelope(t, resp)
		if resp.StatusCode != http.StatusForbidden || env.Code != http.StatusForbidden {
			t.Fatalf("viewer %s = %d code=%d, want 403", path, resp.StatusCode, env.Code)
		}
	}

	// An operator can drain and read back the state.
	resp = post(operator, "nodes/drain", map[string]any{"node": "300", "grace_seconds": 30})
	env = readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusOK || env.Code != 0 {
		t.Fatalf("operator drain = %d code=%d msg=%s", resp.StatusCode, env.Code, env.Msg)
	}
	var state drain.State
	if err := json.Unmarshal(env.Data, &state); err != nil {
		t.Fatal(err)
	}
	if state.NodeID != 300 || state.GraceSeconds != 30 {
		t.Fatalf("drain state = %+v", state)
	}
	resp = post(operator, "nodes/drain-status", map[string]any{"node": "300"})
	env = readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusOK || env.Code != 0 {
		t.Fatalf("drain-status = %d code=%d msg=%s", resp.StatusCode, env.Code, env.Msg)
	}
	var statusWithState struct {
		Draining bool        `json:"draining"`
		State    drain.State `json:"state"`
	}
	if err := json.Unmarshal(env.Data, &statusWithState); err != nil {
		t.Fatal(err)
	}
	if !statusWithState.Draining || statusWithState.State.NodeID != 300 {
		t.Fatalf("drain-status data = %s", env.Data)
	}

	// Unknown nodes are 404 on all three routes.
	for _, path := range []string{"nodes/drain", "nodes/drain-status", "nodes/undrain"} {
		resp := post(operator, path, map[string]any{"node": "no-such-node"})
		env := readAPIEnvelope(t, resp)
		if resp.StatusCode != http.StatusNotFound || env.Code != http.StatusNotFound {
			t.Fatalf("%s unknown node = %d code=%d, want 404", path, resp.StatusCode, env.Code)
		}
	}
	// An out-of-range grace period is rejected.
	resp = post(operator, "nodes/drain", map[string]any{"node": "300", "grace_seconds": 1})
	env = readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusBadRequest || env.Code != http.StatusBadRequest {
		t.Fatalf("short grace = %d code=%d, want 400", resp.StatusCode, env.Code)
	}

	// An operator can undrain; the status reflects it.
	resp = post(operator, "nodes/undrain", map[string]any{"node": "300"})
	env = readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusOK || env.Code != 0 {
		t.Fatalf("operator undrain = %d code=%d msg=%s", resp.StatusCode, env.Code, env.Msg)
	}
	var undrained struct {
		Draining bool `json:"draining"`
	}
	if err := json.Unmarshal(env.Data, &undrained); err != nil {
		t.Fatal(err)
	}
	if undrained.Draining {
		t.Fatal("undrain response still draining")
	}
	resp = post(operator, "nodes/drain-status", map[string]any{"node": "300"})
	env = readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusOK || env.Code != 0 {
		t.Fatalf("drain-status after undrain = %d code=%d msg=%s", resp.StatusCode, env.Code, env.Msg)
	}
	status.Draining = true
	if err := json.Unmarshal(env.Data, &status); err != nil {
		t.Fatal(err)
	}
	if status.Draining {
		t.Fatal("drain-status says draining after undrain")
	}
}
