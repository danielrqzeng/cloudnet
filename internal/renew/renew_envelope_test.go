package renew

import (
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
	"github.com/danielrqzeng/cloudnet/internal/pki"
)

func writeRenewTestState(t *testing.T) string {
	t.Helper()
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	key, csr, err := pki.NewCSR("node-a")
	if err != nil {
		t.Fatal(err)
	}
	certPEM, err := ca.Issue(csr, "node-a", 2*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "node.pem"), certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "node-key.pem"), keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRenewReportsEnvelopeError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req request
		env, err := api.DecodeRequest(raw, &req)
		if err != nil {
			t.Errorf("renew request envelope: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": http.StatusUnauthorized, "msg": "certificate revoked",
			"request_id": env.RequestID, "time": time.Now().UnixMilli(), "data": map[string]any{},
		})
	}))
	defer ts.Close()

	_, err := Once(context.Background(), Config{MgrURL: ts.URL, StateDir: writeRenewTestState(t), Force: true})
	if err == nil || !strings.Contains(err.Error(), "certificate revoked") {
		t.Fatalf("renew error = %v, want server msg", err)
	}
}

func TestRenewRejectsResponseWithoutEnvelopeMetadata(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":0,"data":{"cert":"Y2VydA==","ca":"Y2E="}}`)
	}))
	defer ts.Close()

	_, err := Once(context.Background(), Config{MgrURL: ts.URL, StateDir: writeRenewTestState(t), Force: true})
	if err == nil || !strings.Contains(err.Error(), "request_id is required") {
		t.Fatalf("renew error = %v, want envelope metadata error", err)
	}
}
