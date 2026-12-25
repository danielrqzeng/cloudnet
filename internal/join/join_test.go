package join

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
	"github.com/danielrqzeng/cloudnet/internal/mgr"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/registry"
)

func TestJoinWritesCertificates(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	tokens := pki.NewTokenStore([]byte("test-secret"))
	srv := mgr.NewServer(registry.NewMemory(), "admin", ca, tokens)
	handler := srv.Handler()
	var gotPath string
	var gotReq request
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read join request: %v", err)
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var decoded request
		if _, err := api.DecodeRequest(raw, &decoded); err != nil {
			t.Errorf("join request is not a valid envelope: %v", err)
		}
		gotReq = decoded
		handler.ServeHTTP(w, r)
	}))
	defer ts.Close()

	token, err := tokens.Issue("node-a", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "state")
	err = Run(context.Background(), Config{
		MgrURL: ts.URL,
		Token:  token,
		NodeID: "node-a",
		Index:  300,
		Type:   "proxy",
		Inner: model.Inner{
			Scheme:       "quic",
			ExternalAddr: "127.0.0.1:4433",
		},
		StateDir: dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/cloudnet/node/api/v1/join" {
		t.Fatalf("join path = %q", gotPath)
	}
	if gotReq.Token != token || gotReq.Node.ID != "node-a" || gotReq.Node.Index != 300 || len(gotReq.CSR) == 0 {
		t.Fatalf("join envelope request = %+v", gotReq)
	}

	certPEM, err := os.ReadFile(filepath.Join(dir, "node.pem"))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certPEM)
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:     ca.CertPool(),
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "node-key.pem")); err != nil {
		t.Fatal(err)
	}
}

func TestJoinTLS(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	tokens := pki.NewTokenStore([]byte("test-secret"))
	srv := mgr.NewServer(registry.NewMemory(), "admin", ca, tokens)
	ts := httptest.NewTLSServer(srv.Handler())
	defer ts.Close()

	token, err := tokens.Issue("node-tls", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "state")
	err = Run(context.Background(), Config{
		MgrURL:     ts.URL,
		Token:      token,
		NodeID:     "node-tls",
		Index:      301,
		Type:       "proxy",
		StateDir:   dir,
		HTTPClient: ts.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "node.pem")); err != nil {
		t.Fatal(err)
	}
}

func TestJoinReadsAPIKeyAndWritesControlCredentialFiles(t *testing.T) {
	var gotPath string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		var req request
		env, err := api.DecodeRequest(raw, &req)
		if err != nil {
			t.Errorf("join request envelope: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "", "request_id": env.RequestID, "time": time.Now().UnixMilli(),
			"data": map[string]any{
				"cert":                     []byte("cert-pem"),
				"ca":                       []byte("ca-pem"),
				"api_key":                  "node-api-key",
				"control_url":              "https://mgr.example",
				"control_interval_seconds": 7,
			},
		})
	}))
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "state")
	err := Run(context.Background(), Config{
		MgrURL: ts.URL, Token: "join-token", NodeID: "node-a", Index: 302, Type: "proxy", StateDir: dir,
		Inner: model.Inner{Scheme: "quic", ExternalAddr: "127.0.0.1:4433"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/cloudnet/node/api/v1/join" {
		t.Fatalf("join path = %q", gotPath)
	}
	for name, want := range map[string]string{
		"control-token":    "node-api-key",
		"control-url":      "https://mgr.example",
		"control-interval": "7",
	} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if string(raw) != want {
			t.Fatalf("%s = %q, want %q", name, raw, want)
		}
	}
}

func TestJoinReportsEnvelopeError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req request
		env, err := api.DecodeRequest(raw, &req)
		if err != nil {
			t.Errorf("join request envelope: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": http.StatusUnauthorized, "msg": "join token expired",
			"request_id": env.RequestID, "time": time.Now().UnixMilli(), "data": map[string]any{},
		})
	}))
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "state")
	err := Run(context.Background(), Config{
		MgrURL: ts.URL, Token: "join-token", NodeID: "node-a", Index: 302, Type: "proxy", StateDir: dir,
	})
	if err == nil || !strings.Contains(err.Error(), "join token expired") {
		t.Fatalf("join error = %v, want server msg", err)
	}
}

func TestJoinRejectsResponseWithoutEnvelopeMetadata(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":0,"data":{"cert":"Y2VydA==","ca":"Y2E="}}`)
	}))
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "state")
	err := Run(context.Background(), Config{
		MgrURL: ts.URL, Token: "join-token", NodeID: "node-a", Index: 302, Type: "proxy", StateDir: dir,
	})
	if err == nil || !strings.Contains(err.Error(), "request_id is required") {
		t.Fatalf("join error = %v, want envelope metadata error", err)
	}
}
