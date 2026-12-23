package mgr

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/controlproto"
)

// doAPIWithRequestID posts a valid request envelope with a caller-chosen
// request_id so tests can assert that early node-auth failures echo it.
func doAPIWithRequestID(t *testing.T, url, token, requestID string, data any) *http.Response {
	t.Helper()
	if data == nil {
		data = map[string]any{}
	}
	payload, err := json.Marshal(map[string]any{
		"request_id": requestID,
		"time":       time.Now().UnixMilli(),
		"data":       data,
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestNodeAPIRouteMatrix(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()

	newPaths := []string{
		"/cloudnet/node/api/v1/sync",
		"/cloudnet/node/api/v1/stats",
		"/cloudnet/node/api/v1/session-telemetry/report",
		"/cloudnet/node/api/v1/join",
		"/cloudnet/node/api/v1/renew",
		"/cloudnet/node/api/v1/crl",
	}
	for _, path := range newPaths {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s = %d, want 405", path, resp.StatusCode)
		}
	}

	oldRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/node/sync"},
		{http.MethodPost, "/api/v1/node/stats"},
		{http.MethodPost, "/api/v1/session-telemetry"},
		{http.MethodPost, "/api/v1/join"},
		{http.MethodPost, "/api/v1/renew"},
		{http.MethodGet, "/api/v1/crl"},
	}
	for _, rt := range oldRoutes {
		resp := doJSON(t, rt.method, ts.URL+rt.path, "", map[string]any{})
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", rt.method, rt.path, resp.StatusCode)
		}
	}
}

func TestNodeAPIAuthEnvelopes(t *testing.T) {
	_, ts := testServer(t)
	resp := doAPIWithRequestID(t, ts.URL+"/cloudnet/node/api/v1/sync", "", "rid-node-no-store", controlproto.SyncRequest{})
	env := readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusServiceUnavailable || env.Code != http.StatusServiceUnavailable {
		t.Fatalf("no control store = %d code=%d, want 503 envelope", resp.StatusCode, env.Code)
	}
	if env.RequestID != "rid-node-no-store" {
		t.Fatalf("missing request_id echo = %q", env.RequestID)
	}
	if string(env.Data) != "{}" {
		t.Fatalf("error data = %s, want {}", env.Data)
	}
	ts.Close()

	_, _, _, cts := controlTestServer(t)
	for _, tc := range []struct {
		name  string
		token string
		id    string
	}{
		{"missing", "", "rid-node-missing"},
		{"invalid", "not-a-node-token", "rid-node-invalid"},
	} {
		resp := doAPIWithRequestID(t, cts.URL+"/cloudnet/node/api/v1/sync", tc.token, tc.id, controlproto.SyncRequest{})
		env := readAPIEnvelope(t, resp)
		if resp.StatusCode != http.StatusUnauthorized || env.Code != http.StatusUnauthorized {
			t.Fatalf("%s token = %d code=%d, want 401 envelope", tc.name, resp.StatusCode, env.Code)
		}
		if env.RequestID != tc.id {
			t.Fatalf("%s token request_id = %q, want %q", tc.name, env.RequestID, tc.id)
		}
		if string(env.Data) != "{}" {
			t.Fatalf("%s token error data = %s, want {}", tc.name, env.Data)
		}
		if env.Msg == "" {
			t.Fatalf("%s token error has empty msg", tc.name)
		}
	}
}
