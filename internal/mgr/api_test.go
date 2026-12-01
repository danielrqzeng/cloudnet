package mgr

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/registry"
	"github.com/danielrqzeng/cloudnet/internal/session"
)

func testServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(registry.NewMemory(), "admin-token", ca, pki.NewTokenStore([]byte("test-secret")), []string{"127.0.0.1:2379"})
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

func TestPutAndListNodes(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()

	n := model.NodeRegistration{
		ID:     "ep-hk-01",
		Labels: map[string]string{"region": "hk"},
		Inner:  model.Inner{Scheme: "quic", ExternalAddr: "1.2.3.4:4433"},
	}
	resp := doJSON(t, http.MethodPut, ts.URL+"/api/v1/nodes/ep-hk-01", "admin-token", n)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put status %d", resp.StatusCode)
	}
	resp = doJSON(t, http.MethodGet, ts.URL+"/api/v1/nodes?label=region=hk", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status %d", resp.StatusCode)
	}
	var out struct {
		Nodes []model.NodeRegistration `json:"nodes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Nodes) != 1 || out.Nodes[0].ID != "ep-hk-01" {
		t.Fatalf("unexpected nodes: %+v", out.Nodes)
	}
}

func TestJoinIssuesCertAndBurnsToken(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()

	resp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/join-tokens", "admin-token", issueTokenRequest{
		NodeID: "node-a", TTLSeconds: 60,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("token status %d", resp.StatusCode)
	}
	var tok struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil {
		t.Fatal(err)
	}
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
			Inner: model.Inner{Scheme: "quic", ExternalAddr: "1.2.3.4:4433"},
		},
	}
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/v1/join", "", req)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("join status %d", resp.StatusCode)
	}
	var jr joinResponse
	if err := json.NewDecoder(resp.Body).Decode(&jr); err != nil {
		t.Fatal(err)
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

	// Replay must fail.
	resp = doJSON(t, http.MethodPost, ts.URL+"/api/v1/join", "", req)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replay status %d, want 401", resp.StatusCode)
	}
}

func TestConfigAPI(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	s.SetConfig(config.New(matrix.NewMemoryKV(), "/cloudnet"))

	resp := doJSON(t, http.MethodPut, ts.URL+"/api/v1/config/probe_interval_second", "admin-token", configValue{Value: "2"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("put status %d", resp.StatusCode)
	}
	resp = doJSON(t, http.MethodGet, ts.URL+"/api/v1/config/probe_interval_second", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get status %d", resp.StatusCode)
	}
	var got configValue
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Value != "2" {
		t.Fatalf("got %q", got.Value)
	}
}

func TestDashboard(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/")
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

	resp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/revoke", "admin-token", map[string]string{"serial": serial})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke status %d", resp.StatusCode)
	}
	crlResp, err := http.Get(ts.URL + "/api/v1/crl")
	if err != nil {
		t.Fatal(err)
	}
	defer crlResp.Body.Close()
	crlPEM, _ := io.ReadAll(crlResp.Body)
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
	resp, err := http.Get(ts.URL + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	resp.Body.Close()
	s.SetReady(func(context.Context) error { return errors.New("etcd down") })
	resp, err = http.Get(ts.URL + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestSessionsAPI(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	kv := matrix.NewMemoryKV()
	s.SetSessions(kv, "/cloudnet")
	st := session.Stats{
		Session: 7, NodeID: 1, SrcNode: 1, DstNode: 2, Port: 9000,
		Scheme: "tcp", Start: time.Now().Add(-time.Minute), End: time.Now(),
		DurationMS: 1000, BytesIn: 10, BytesOut: 20, CloseReason: "eof",
	}
	b, _ := json.Marshal(st)
	if err := kv.Put(context.Background(), st.Key("/cloudnet"), string(b)); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(ts.URL + "/api/v1/sessions")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Sessions []session.Stats `json:"sessions"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Sessions) != 1 || out.Sessions[0].Session != 7 {
		t.Fatalf("got %+v", out.Sessions)
	}
}

func TestSessionBatchAPI(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	store, err := session.OpenSQLite(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s.SetSessionStore(store)

	now := time.Now()
	st := session.Stats{
		Session: 9, NodeID: 1, SrcNode: 1, DstNode: 2, Port: 9000,
		Scheme: "tcp", Start: now, End: now.Add(time.Second),
		DurationMS: 1000, BytesIn: 10, BytesOut: 20, CloseReason: "eof",
	}
	batch := session.Batch{
		Stats: []session.Stats{st},
		Buckets: []session.Bucket{
			{NodeID: 1, Session: 9, Start: now, Direction: "up", Bytes: 10},
		},
		Paths: []session.PathStat{
			{NodeID: 1, Session: 9, Addr: "proxy-a:17000", RTTms: 10, Primary: true, Switches: 1, Updated: now},
		},
	}
	resp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/session-batches", "", batch)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ingest status %d", resp.StatusCode)
	}
	resp, err = http.Get(ts.URL + "/api/v1/sessions")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list struct {
		Sessions []session.Stats `json:"sessions"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if len(list.Sessions) != 1 {
		t.Fatalf("sessions %d", len(list.Sessions))
	}
	detail, err := http.Get(ts.URL + "/api/v1/sessions/" + st.ID())
	if err != nil {
		t.Fatal(err)
	}
	defer detail.Body.Close()
	if detail.StatusCode != http.StatusOK {
		t.Fatalf("detail %d", detail.StatusCode)
	}
	var detailBody struct {
		Paths []session.PathStat `json:"paths"`
	}
	if err := json.NewDecoder(detail.Body).Decode(&detailBody); err != nil {
		t.Fatal(err)
	}
	if len(detailBody.Paths) != 1 || !detailBody.Paths[0].Primary {
		t.Fatalf("paths %+v", detailBody.Paths)
	}
}

func TestSessionKeyAPI(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]string{"role": "embed", "public_key": base64.StdEncoding.EncodeToString(pub)}
	resp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/session-keys", "admin-token", body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add %d", resp.StatusCode)
	}
	var key SessionKey
	if err := json.NewDecoder(resp.Body).Decode(&key); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if key.ID == "" || key.Revoked {
		t.Fatalf("key %+v", key)
	}

	resp = doJSON(t, http.MethodGet, ts.URL+"/api/v1/session-keys?role=embed", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list %d", resp.StatusCode)
	}
	var list struct {
		Keys []SessionKey `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(list.Keys) != 1 {
		t.Fatalf("keys %+v", list.Keys)
	}

	resp = doJSON(t, http.MethodDelete, ts.URL+"/api/v1/session-keys/"+key.ID, "admin-token", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestSessionKeyWatch(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	s.SetKeyKV(matrix.NewMemoryKV(), "/cloudnet")
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]string{"role": "embed", "public_key": base64.StdEncoding.EncodeToString(pub)}
	resp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/session-keys", "admin-token", body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add %d", resp.StatusCode)
	}
	resp.Body.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/session-keys/watch?role=embed", nil)
	stream, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	reader := bufio.NewReader(stream.Body)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "data: ") {
			var got struct {
				Keys []SessionKey `json:"keys"`
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &got); err != nil {
				t.Fatal(err)
			}
			if len(got.Keys) != 1 {
				t.Fatalf("keys %+v", got.Keys)
			}
			return
		}
	}
}
