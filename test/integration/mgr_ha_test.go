package integration

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/mgr"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/registry"
)

func TestMgrHAJoin(t *testing.T) {
	cli := startEtcd(t)
	prefix := fmt.Sprintf("/cloudnet-ha-%d", time.Now().UnixNano())
	ca, err := pki.NewCA("cloudnet-ha")
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte("shared-ha-secret")
	storeA := registry.NewEtcdClient(cli, prefix)
	storeB := registry.NewEtcdClient(cli, prefix)

	srvA := mgr.NewServer(storeA, "admin", ca, pki.NewEtcdTokenStore(cli, prefix, secret), []string{"127.0.0.1:2379"})
	srvB := mgr.NewServer(storeB, "admin", ca, pki.NewEtcdTokenStore(cli, prefix, secret), []string{"127.0.0.1:2379"})
	tsA := httptest.NewServer(srvA.Handler())
	defer tsA.Close()
	tsB := httptest.NewServer(srvB.Handler())
	defer tsB.Close()

	body := strings.NewReader(`{"node_id":"node-ha","ttl_seconds":60}`)
	req, _ := http.NewRequest(http.MethodPost, tsA.URL+"/api/v1/join-tokens", body)
	req.Header.Set("Authorization", "Bearer admin")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("issue status %d", resp.StatusCode)
	}
	var issued struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&issued); err != nil {
		t.Fatal(err)
	}

	_, csr, err := pki.NewCSR("node-ha")
	if err != nil {
		t.Fatal(err)
	}
	node := model.NodeRegistration{
		ID: "node-ha", Index: 9,
		Inner: model.Inner{Scheme: "quic", ExternalAddr: "127.0.0.1:4433"},
	}
	joinBody, _ := json.Marshal(map[string]any{"token": issued.Token, "csr": csr, "node": node})
	jresp, err := http.Post(tsB.URL+"/api/v1/join", "application/json", strings.NewReader(string(joinBody)))
	if err != nil {
		t.Fatal(err)
	}
	defer jresp.Body.Close()
	if jresp.StatusCode != http.StatusOK {
		t.Fatalf("join on replica B status %d", jresp.StatusCode)
	}
	var joined struct {
		Cert []byte `json:"cert"`
	}
	if err := json.NewDecoder(jresp.Body).Decode(&joined); err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(joined.Cert)
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cert.Verify(x509.VerifyOptions{
		Roots: ca.CertPool(), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}); err != nil {
		t.Fatal(err)
	}
}
