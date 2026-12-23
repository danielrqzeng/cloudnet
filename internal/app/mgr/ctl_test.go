package appmgr

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
)

type ctlCall struct {
	method string
	path   string
	token  string
	req    api.Request
	data   map[string]any
}

// TestCtlUserAPIsUseEnvelopes verifies that the user-facing ctl commands POST a
// request envelope to the new mgr API paths and print only the response data.
func TestCtlUserAPIsUseEnvelopes(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
		data map[string]any
	}{
		{"nodes", []string{"nodes"}, "nodes/list", map[string]any{}},
		{"topology", []string{"topology"}, "topology/get", map[string]any{}},
		{"sessions", []string{"sessions", "--limit", "5"}, "sessions/list", map[string]any{"limit": float64(5)}},
		{"config set", []string{"config", "set", "log.level", "debug"}, "config/set", map[string]any{"key": "log.level", "value": "debug"}},
		{"issue token", []string{"issue-token", "--ttl", "120", "node-1"}, "join-tokens/create", map[string]any{"node_id": "node-1", "ttl_seconds": float64(120)}},
		{"revoke", []string{"revoke", "01ab"}, "certificates/revoke", map[string]any{"serial": "01ab"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got ctlCall
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got.method = r.Method
				got.path = r.URL.Path
				got.token = r.Header.Get("Authorization")
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read request: %v", err)
					return
				}
				req, err := api.DecodeRequest(body, &got.data)
				if err != nil {
					t.Errorf("decode request: %v", err)
					return
				}
				got.req = req
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0, "msg": "", "request_id": req.RequestID,
					"time": time.Now().UnixMilli(), "data": map[string]any{"ok": true},
				})
			}))
			defer ts.Close()

			args := append([]string{"--mgr", ts.URL, "--token", "tok"}, tc.args...)
			out := captureStdout(t, func() error { return runCtl(args) })

			if got.method != http.MethodPost {
				t.Fatalf("method = %q, want POST", got.method)
			}
			if got.path != "/cloudnet/mgr/api/v1/"+tc.want {
				t.Fatalf("path = %q, want %q", got.path, "/cloudnet/mgr/api/v1/"+tc.want)
			}
			if got.token != "Bearer tok" {
				t.Fatalf("authorization = %q", got.token)
			}
			if got.req.RequestID == "" || got.req.Time <= 0 {
				t.Fatalf("request envelope = %+v", got.req)
			}
			if !jsonEqual(got.data, tc.data) {
				t.Fatalf("request data = %#v, want %#v", got.data, tc.data)
			}
			if strings.TrimSpace(out) != `{"ok":true}` {
				t.Fatalf("stdout = %q, want response data only", out)
			}
		})
	}
}

func TestCtlReturnsEnvelopeError(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var data map[string]any
				body, _ := io.ReadAll(r.Body)
				req, _ := api.DecodeRequest(body, &data)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": status, "msg": "denied by mgr", "request_id": req.RequestID,
					"time": time.Now().UnixMilli(), "data": map[string]any{},
				})
			}))
			defer ts.Close()
			err := runCtl([]string{"--mgr", ts.URL, "nodes"})
			if err == nil || !strings.Contains(err.Error(), "denied by mgr") {
				t.Fatalf("err = %v, want envelope message", err)
			}
		})
	}
}

func jsonEqual(a, b map[string]any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func captureStdout(t *testing.T, fn func() error) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	outC := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(r)
		outC <- string(b)
	}()
	runErr := fn()
	_ = w.Close()
	os.Stdout = old
	out := <-outC
	_ = r.Close()
	if runErr != nil {
		t.Fatalf("ctl failed: %v", runErr)
	}
	return out
}
