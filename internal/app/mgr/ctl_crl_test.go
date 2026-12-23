package appmgr

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
)

const testCRLPEM = "-----BEGIN X509 CRL-----\nMIIC\n-----END X509 CRL-----\n"

func TestCtlCRLPostsPublicEnvelopeAndWritesPEM(t *testing.T) {
	var gotMethod, gotPath, gotAuth, gotRequestID string
	var gotData map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read crl request: %v", err)
			return
		}
		env, err := api.DecodeRequest(raw, &gotData)
		if err != nil {
			t.Errorf("crl request is not a valid envelope: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotRequestID = env.RequestID
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "msg": "", "request_id": env.RequestID, "time": time.Now().UnixMilli(),
			"data": map[string]string{"crl_pem": testCRLPEM},
		})
	}))
	defer ts.Close()

	out := captureStdout(t, func() error {
		return runCtl([]string{"--mgr", ts.URL, "--token", "mgr-token", "crl"})
	})
	if out != testCRLPEM {
		t.Fatalf("stdout = %q, want CRL PEM only", out)
	}
	if gotMethod != http.MethodPost || gotPath != "/cloudnet/node/api/v1/crl" {
		t.Fatalf("crl request = %s %s", gotMethod, gotPath)
	}
	if gotAuth != "" {
		t.Fatalf("crl Authorization = %q, want no mgr token on public node API", gotAuth)
	}
	if gotRequestID == "" || gotData == nil || len(gotData) != 0 {
		t.Fatalf("crl envelope request = %v (request_id=%q), want empty data object", gotData, gotRequestID)
	}

	outFile := filepath.Join(t.TempDir(), "crl.pem")
	if got := captureStdout(t, func() error {
		return runCtl([]string{"--mgr", ts.URL, "crl", "--out", outFile})
	}); got != "" {
		t.Fatalf("crl --out stdout = %q, want empty", got)
	}
	written, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(written) != testCRLPEM {
		t.Fatalf("crl file = %q", written)
	}
}

func TestCtlCRLReportsEnvelopeError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req map[string]any
		env, err := api.DecodeRequest(raw, &req)
		if err != nil {
			t.Errorf("crl request envelope: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": http.StatusForbidden, "msg": "crl endpoint refused the request",
			"request_id": env.RequestID, "time": time.Now().UnixMilli(), "data": map[string]any{},
		})
	}))
	defer ts.Close()

	err := runCtl([]string{"--mgr", ts.URL, "crl"})
	if err == nil || !strings.Contains(err.Error(), "crl endpoint refused the request") {
		t.Fatalf("err = %v, want envelope message", err)
	}
}

func TestCtlCRLRejectsResponseWithoutEnvelopeMetadata(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":0,"data":{"crl_pem":"x"}}`)
	}))
	defer ts.Close()

	err := runCtl([]string{"--mgr", ts.URL, "crl"})
	if err == nil || !strings.Contains(err.Error(), "request_id is required") {
		t.Fatalf("err = %v, want envelope metadata error", err)
	}
}
