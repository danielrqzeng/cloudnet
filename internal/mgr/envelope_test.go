package mgr

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
)

func TestEnvelopeValidationMatrix(t *testing.T) {
	s := &Server{}
	cases := []struct {
		name     string
		body     string
		wantID   string
		wantEcho bool
	}{
		{"missing request_id", `{"time":1700000000000,"data":{}}`, "", false},
		{"invalid time", `{"request_id":"req-time","time":0,"data":{}}`, "req-time", true},
		{"missing data", `{"request_id":"req-data","time":1700000000000}`, "req-data", true},
		{"non-object data", `{"request_id":"req-array","time":1700000000000,"data":[]}`, "req-array", true},
		{"trailing json", `{"request_id":"req-tail","time":1700000000000,"data":{}}{}`, "req-tail", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/cloudnet/mgr/api/v1/nodes/list", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			var dst map[string]any
			if s.readAPI(rec, req, &dst) {
				t.Fatal("readAPI accepted invalid envelope")
			}
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			var env api.Response
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("response is not an envelope: %v (%s)", err, rec.Body.String())
			}
			if env.Code != http.StatusBadRequest {
				t.Fatalf("code = %d, want 400", env.Code)
			}
			if env.Msg == "" {
				t.Fatal("error msg is empty")
			}
			if string(env.Data) != "{}" {
				t.Fatalf("error data = %q, want {}", env.Data)
			}
			if env.Time <= 0 {
				t.Fatalf("response time = %d, want server timestamp", env.Time)
			}
			if tc.wantEcho && env.RequestID != tc.wantID {
				t.Fatalf("request_id = %q, want echoed %q", env.RequestID, tc.wantID)
			}
			if !tc.wantEcho && env.RequestID == "" {
				t.Fatal("generated request_id is empty")
			}
			if rec.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("content-type = %q", rec.Header().Get("Content-Type"))
			}
		})
	}
}

func TestAPIResponseEchoAndErrorEnvelope(t *testing.T) {
	s := &Server{}
	body := `{"request_id":"req-echo-1","time":1700000000000,"data":{"k":"v"}}`
	req := httptest.NewRequest(http.MethodPost, "/cloudnet/mgr/api/v1/nodes/list", strings.NewReader(body))
	rec := httptest.NewRecorder()
	var dst map[string]string
	if !s.readAPI(rec, req, &dst) {
		t.Fatalf("readAPI rejected valid envelope: %s", rec.Body.String())
	}
	if dst["k"] != "v" {
		t.Fatalf("decoded data = %#v", dst)
	}
	if got := requestIDOf(req); got != "req-echo-1" {
		t.Fatalf("requestIDOf = %q", got)
	}
	s.apiData(rec, req, map[string]any{"nodes": []string{}})
	var env api.Response
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || env.Code != 0 || env.Msg != "" {
		t.Fatalf("success envelope = status %d, %+v", rec.Code, env)
	}
	if env.RequestID != "req-echo-1" {
		t.Fatalf("request_id = %q, want echo", env.RequestID)
	}
	if env.Time <= 0 {
		t.Fatalf("time = %d", env.Time)
	}
	var data struct {
		Nodes []string `json:"nodes"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil || data.Nodes == nil {
		t.Fatalf("success data = %s (%v)", env.Data, err)
	}

	rec2 := httptest.NewRecorder()
	s.apiError(rec2, req, http.StatusBadRequest, "bad request detail")
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("error status = %d", rec2.Code)
	}
	var env2 struct {
		Code      int             `json:"code"`
		Msg       string          `json:"msg"`
		RequestID string          `json:"request_id"`
		Time      int64           `json:"time"`
		Data      json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &env2); err != nil {
		t.Fatal(err)
	}
	if env2.Code != 400 || env2.Msg != "bad request detail" || env2.RequestID != "req-echo-1" {
		t.Fatalf("error envelope = %+v", env2)
	}
	if string(env2.Data) != "{}" {
		t.Fatalf("error data = %q", env2.Data)
	}
}

func TestAPIErrorGeneratesRequestID(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`not json`))
	rec := httptest.NewRecorder()
	if s.readAPI(rec, req, &struct{}{}) {
		t.Fatal("readAPI accepted invalid json")
	}
	var env api.Response
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.RequestID == "" || len(env.RequestID) != 32 {
		t.Fatalf("generated request_id = %q, want 32 hex chars", env.RequestID)
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestReadAPIInvalidDestinationIsServerError(t *testing.T) {
	s := &Server{}
	body := `{"request_id":"req-dst","time":1700000000000,"data":{}}`
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(body))
	rec := httptest.NewRecorder()
	if s.readAPI(rec, req, map[string]any{}) {
		t.Fatal("readAPI accepted non-pointer destination")
	}
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	var env api.Response
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Code != http.StatusInternalServerError || env.RequestID != "req-dst" {
		t.Fatalf("envelope = %+v", env)
	}
	if env.Msg == "" {
		t.Fatal("msg is empty")
	}
}

func TestAPIDataNilIsEmptyObject(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"request_id":"req-nil","time":1700000000000,"data":{}}`))
	rec := httptest.NewRecorder()
	if !s.readAPI(rec, req, &struct{}{}) {
		t.Fatal("readAPI failed")
	}
	s.apiData(rec, req, nil)
	var env struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Code != 0 || string(env.Data) != "{}" {
		t.Fatalf("envelope = %+v data=%q", env, env.Data)
	}
}

func TestNewSystemRoutes(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	for _, path := range []string{"/cloudnet/system/healthz", "/cloudnet/system/readyz"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d", path, resp.StatusCode)
		}
		if strings.TrimSpace(string(body)) != "ok" {
			t.Fatalf("%s body = %q", path, body)
		}
		if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") {
			t.Fatalf("%s content-type = %q", path, resp.Header.Get("Content-Type"))
		}
	}
	for _, path := range []string{"/healthz", "/readyz"} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("old %s status = %d, want 404", path, resp.StatusCode)
		}
	}
}

func TestRouteMatrix(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	paths404 := []string{
		"/cloudnet/mgr/unknown",
		"/cloudnet/mgr/nope/deeper",
		"/api/v1/nodes",
		"/",
		"/login",
		"/assets/topology.js",
		"/config",
		"/nodes",
		"/sessions",
		"/topology",
		"/traffic",
	}
	for _, path := range paths404 {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", path, resp.StatusCode)
		}
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(ts.URL + "/cloudnet/mgr")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/cloudnet/mgr/" {
		t.Fatalf("GET /cloudnet/mgr = %d %q, want 302 /cloudnet/mgr/", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, err = http.Get(ts.URL + "/cloudnet/mgr/api/v1/nodes/list")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET mgr API = %d, want 405", resp.StatusCode)
	}
	resp, err = http.Get(ts.URL + "/cloudnet/mgr/assets/api.js")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "mgrAPI") {
		t.Fatalf("api.js = %d, body missing mgrAPI", resp.StatusCode)
	}
}

// newAPIRequest builds a POST request carrying a valid mgr request envelope.
func newAPIRequest(t *testing.T, method, url string, data any) *http.Request {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"request_id": "test-request-id",
		"time":       time.Now().UnixMilli(),
		"data":       data,
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(method, url, strings.NewReader(string(payload)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	return req
}
