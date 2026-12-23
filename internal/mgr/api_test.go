package mgr

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/registry"
)

func testServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(registry.NewMemory(), "admin-token", ca, pki.NewTokenStore([]byte("test-secret")))
	s.testBypassAuth = true
	return s, httptest.NewServer(s.Handler())
}

func doJSON(t *testing.T, method, url, token string, body any) *http.Response {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, url, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// apiTestEnvelope mirrors the response envelope asserted by mgr user API tests.
type apiTestEnvelope struct {
	Code      int             `json:"code"`
	Msg       string          `json:"msg"`
	RequestID string          `json:"request_id"`
	Time      int64           `json:"time"`
	Data      json.RawMessage `json:"data"`
}

// doAPI sends a mgr user API request envelope. Legacy node APIs keep using
// doJSON with their old direct-JSON protocol until Task 3.
func doAPI(t *testing.T, url, token string, data any) *http.Response {
	t.Helper()
	return doAPIWith(t, http.DefaultClient, url, token, data)
}

func doAPIWith(t *testing.T, c *http.Client, url, token string, data any) *http.Response {
	t.Helper()
	if data == nil {
		data = map[string]any{}
	}
	body, err := api.EncodeRequest(data)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func readAPIEnvelope(t *testing.T, resp *http.Response) apiTestEnvelope {
	t.Helper()
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var env apiTestEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("decode response envelope %q: %v", raw, err)
	}
	return env
}

func decodeAPIData(t *testing.T, resp *http.Response, dst any) {
	t.Helper()
	env := readAPIEnvelope(t, resp)
	if env.Code != 0 {
		t.Fatalf("api code %d: %s", env.Code, env.Msg)
	}
	if err := json.Unmarshal(env.Data, dst); err != nil {
		t.Fatalf("decode response data %q: %v", env.Data, err)
	}
}

func TestPutAndListNodes(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()

	n := model.NodeRegistration{
		ID:     "ep-hk-01",
		Labels: map[string]string{"region": "hk"},
		Inner: model.Inner{
			Scheme:       "quic",
			ExternalAddr: "1.2.3.4:4433",
		},
	}
	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/nodes/update", "admin-token", n)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put status %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/nodes/list", "", map[string]any{"labels": []string{"region=hk"}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status %d", resp.StatusCode)
	}
	var out struct {
		Nodes []model.NodeRegistration `json:"nodes"`
	}
	decodeAPIData(t, resp, &out)
	if len(out.Nodes) != 1 || out.Nodes[0].ID != "ep-hk-01" {
		t.Fatalf("unexpected nodes: %+v", out.Nodes)
	}
}

func TestJoinIssuesCertAndBurnsToken(t *testing.T) {
	s, _, _, ts := controlTestServer(t)

	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/join-tokens/create", "admin-token", issueTokenRequest{
		NodeID:     "node-a",
		TTLSeconds: 60,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("token status %d", resp.StatusCode)
	}
	var tok struct {
		Token string `json:"token"`
	}
	decodeAPIData(t, resp, &tok)
	if tok.Token == "" {
		t.Fatal("empty token")
	}

	_, csr, err := pki.NewCSR("node-a")
	if err != nil {
		t.Fatal(err)
	}
	req := joinRequest{
		Token: tok.Token,
		CSR:   csr,
		Node: model.NodeRegistration{
			ID:    "node-a",
			Index: 201,
			Type:  "embed",
			Inner: model.Inner{
				Scheme:       "quic",
				ExternalAddr: "1.2.3.4:4433",
			},
		},
	}
	resp = doAPI(t, ts.URL+"/cloudnet/node/api/v1/join", "", req)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("join status %d: %s", resp.StatusCode, body)
	}
	env := readAPIEnvelope(t, resp)
	if env.Code != 0 {
		t.Fatalf("join code %d: %s", env.Code, env.Msg)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(env.Data, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["control_token"]; ok {
		t.Fatalf("join response still has control_token: %s", env.Data)
	}
	if _, ok := raw["api_key"]; !ok {
		t.Fatalf("join response missing api_key: %s", env.Data)
	}
	var jr joinResponse
	if err := json.Unmarshal(env.Data, &jr); err != nil {
		t.Fatal(err)
	}
	if jr.APIKey == "" {
		t.Fatal("empty api_key")
	}
	if jr.ControlURL != s.controlURL || jr.ControlIntervalSeconds != int(s.controlSync/time.Second) {
		t.Fatalf("join control fields = %q/%d", jr.ControlURL, jr.ControlIntervalSeconds)
	}
	block, _ := pem.Decode(jr.Cert)
	if block == nil {
		t.Fatal("no cert")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:       s.ca.CertPool(),
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		CurrentTime: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	// 重放必须失败。
	resp = doAPI(t, ts.URL+"/cloudnet/node/api/v1/join", "", req)
	if resp.StatusCode != http.StatusUnauthorized {
		resp.Body.Close()
		t.Fatalf("replay status %d, want 401", resp.StatusCode)
	}
	replayEnv := readAPIEnvelope(t, resp)
	if replayEnv.Code != http.StatusUnauthorized {
		t.Fatalf("replay code %d, want 401", replayEnv.Code)
	}
}

func TestConfigAPI(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	s.SetConfig(config.New(matrix.NewMemoryKV(), "/cloudnet"))

	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/config/set", "admin-token", map[string]string{"key": "probe_interval_second", "value": "2"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put status %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/config/get", "", map[string]string{"key": "probe_interval_second"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get status %d", resp.StatusCode)
	}
	var got configValue
	decodeAPIData(t, resp, &got)
	if got.Value != "2" {
		t.Fatalf("got %q", got.Value)
	}
}

func TestDashboard(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/cloudnet/mgr/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !bytes.Contains(body, []byte("CloudNet")) {
		t.Fatalf("unexpected body")
	}
}

func TestRevokeAndCRL(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	s.SetRevocations(pki.NewMemoryRevocations())

	_, csr, err := pki.NewCSR("node-a")
	if err != nil {
		t.Fatal(err)
	}
	certPEM, err := s.ca.Issue(csr, "node-a", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certPEM)
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	serial := leaf.SerialNumber.Text(16)

	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/certificates/revoke", "admin-token", map[string]string{"serial": serial})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke status %d", resp.StatusCode)
	}
	crlResp := doAPI(t, ts.URL+"/cloudnet/node/api/v1/crl", "", map[string]any{})
	crlEnv := readAPIEnvelope(t, crlResp)
	if crlResp.StatusCode != http.StatusOK || crlEnv.Code != 0 {
		t.Fatalf("crl = %d code=%d msg=%s", crlResp.StatusCode, crlEnv.Code, crlEnv.Msg)
	}
	var crlOut struct {
		CRLPEM string `json:"crl_pem"`
	}
	if err := json.Unmarshal(crlEnv.Data, &crlOut); err != nil {
		t.Fatal(err)
	}
	crlPEM := []byte(crlOut.CRLPEM)
	if block, _ := pem.Decode(crlPEM); block == nil || block.Type != "X509 CRL" {
		t.Fatalf("crl_pem is not a PEM CRL: %q", crlOut.CRLPEM)
	}
	oldCredResp, err := http.Get(ts.URL + "/api/v1/crl")
	if err != nil {
		t.Fatal(err)
	}
	oldCredResp.Body.Close()
	if oldCredResp.StatusCode != http.StatusNotFound {
		t.Fatalf("old GET crl = %d, want 404", oldCredResp.StatusCode)
	}
	list, err := pki.ParseCRL(crlPEM)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.RevokedCertificateEntries) != 1 || list.RevokedCertificateEntries[0].SerialNumber.Cmp(leaf.SerialNumber) != 0 {
		t.Fatalf("unexpected CRL entries")
	}
}

func TestReadyz(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/cloudnet/system/readyz")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	resp.Body.Close()
	s.SetReady(func(context.Context) error { return errors.New("control store down") })
	resp, err = http.Get(ts.URL + "/cloudnet/system/readyz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestDependencyNotReadyReturns503(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	base := ts.URL + "/cloudnet/mgr/api/v1/"
	for _, tc := range []struct {
		path string
		data any
	}{
		{"config/get", map[string]string{"key": "log.level"}},
		{"config/set", map[string]string{"key": "log.level", "value": "debug"}},
		{"config/delete", map[string]string{"key": "log.level"}},
		{"certificates/revoke", map[string]string{"serial": "01ab"}},
	} {
		resp := doAPI(t, base+tc.path, "admin-token", tc.data)
		env := readAPIEnvelope(t, resp)
		if resp.StatusCode != http.StatusServiceUnavailable || env.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s = %d code=%d, want 503", tc.path, resp.StatusCode, env.Code)
		}
		if string(env.Data) != "{}" {
			t.Fatalf("%s data = %q, want {}", tc.path, env.Data)
		}
	}
}

func TestCRLRequiresEnvelopeAndEchoesRequestID(t *testing.T) {
	s, ts := testServer(t)
	s.SetRevocations(pki.NewMemoryRevocations())
	defer ts.Close()

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/cloudnet/node/api/v1/crl", bytes.NewReader([]byte("{bad")))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	env := readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusBadRequest || env.Code != http.StatusBadRequest {
		t.Fatalf("invalid CRL envelope = %d code=%d, want 400", resp.StatusCode, env.Code)
	}
	if string(env.Data) != "{}" {
		t.Fatalf("invalid CRL envelope data = %s, want {}", env.Data)
	}

	resp = doAPIWithRequestID(t, ts.URL+"/cloudnet/node/api/v1/crl", "", "rid-crl-echo", map[string]any{})
	env = readAPIEnvelope(t, resp)
	if resp.StatusCode != http.StatusOK || env.Code != 0 {
		t.Fatalf("CRL success = %d code=%d msg=%s", resp.StatusCode, env.Code, env.Msg)
	}
	if env.RequestID != "rid-crl-echo" {
		t.Fatalf("CRL request_id = %q, want rid-crl-echo", env.RequestID)
	}
}
