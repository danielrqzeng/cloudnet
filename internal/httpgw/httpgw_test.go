package httpgw

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/pki"
)

func TestTLSHTTP2Gateway(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-http")
	if err != nil {
		t.Fatal(err)
	}
	key, csr, err := pki.NewCSR("http-gw")
	if err != nil {
		t.Fatal(err)
	}
	certPEM, err := ca.IssueWithSANs(csr, "http-gw", time.Hour, []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(key)
	dir := t.TempDir()
	certFile := filepath.Join(dir, "cert.pem")
	keyFile := filepath.Join(dir, "key.pem")
	_ = os.WriteFile(certFile, certPEM, 0o600)
	_ = os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{
		Type:  "EC PRIVATE KEY",
		Bytes: keyDER,
	}), 0o600)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gw := New(Config{
		ListenAddr:  "127.0.0.1:0",
		TLSCertFile: certFile,
		TLSKeyFile:  keyFile,
	})
	go func() { _ = gw.Run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for gw.Addr() == "" {
		if time.Now().After(deadline) {
			t.Fatal("gateway not ready")
		}
		time.Sleep(10 * time.Millisecond)
	}

	tr := &http.Transport{
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
		ForceAttemptHTTP2: true,
	}
	client := &http.Client{Transport: tr}
	resp, err := client.Get("https://" + gw.Addr() + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if resp.ProtoMajor != 2 {
		t.Fatalf("proto %s, want HTTP/2", resp.Proto)
	}
}

func startGateway(t *testing.T, cfg Config) *Gateway {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	gw := New(cfg)
	go func() { _ = gw.Run(ctx) }()
	deadline := time.Now().Add(3 * time.Second)
	for gw.Addr() == "" {
		if time.Now().After(deadline) {
			t.Fatal("gateway not ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return gw
}

func TestHealthAndRateLimit(t *testing.T) {
	gw := startGateway(t, Config{
		ListenAddr:     "127.0.0.1:0",
		RequestsPerSec: 1,
		Burst:          1,
	})
	base := "http://" + gw.Addr()

	resp, err := http.Get(base + "/cloudnet/system/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health %d", resp.StatusCode)
	}

	resp, err = http.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("first %d", resp.StatusCode)
	}
	resp, err = http.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second %d", resp.StatusCode)
	}
}

func TestMaxBody(t *testing.T) {
	gw := startGateway(t, Config{
		ListenAddr:   "127.0.0.1:0",
		MaxBodyBytes: 5,
	})
	resp, err := http.Post("http://"+gw.Addr()+"/", "text/plain", bytes.NewReader([]byte("0123456789")))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d", resp.StatusCode)
	}
}
