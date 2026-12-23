package appproxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
)

func TestFetchCRLPostsEnvelopeWithNodeKey(t *testing.T) {
	const crlPEM = "-----BEGIN X509 CRL-----\nMIIC\n-----END X509 CRL-----\n"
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
			"data": map[string]string{"crl_pem": crlPEM},
		})
	}))
	defer ts.Close()

	got, err := fetchCRL(context.Background(), ts.URL+"/cloudnet/node/api/v1/crl", "node-api-key")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != crlPEM {
		t.Fatalf("crl = %q", got)
	}
	if gotMethod != http.MethodPost || gotPath != "/cloudnet/node/api/v1/crl" {
		t.Fatalf("crl request = %s %s", gotMethod, gotPath)
	}
	if gotAuth != "Bearer node-api-key" {
		t.Fatalf("crl Authorization = %q", gotAuth)
	}
	if gotRequestID == "" || gotData == nil || len(gotData) != 0 {
		t.Fatalf("crl envelope request = %v (request_id=%q), want empty data object", gotData, gotRequestID)
	}
}

func TestFetchCRLErrorPreservesEnvelopeMessage(t *testing.T) {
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
			"code": http.StatusForbidden, "msg": "node API key was rejected",
			"request_id": env.RequestID, "time": time.Now().UnixMilli(), "data": map[string]any{},
		})
	}))
	defer ts.Close()

	_, err := fetchCRL(context.Background(), ts.URL+"/cloudnet/node/api/v1/crl", "bad-key")
	if err == nil || !strings.Contains(err.Error(), "node API key was rejected") {
		t.Fatalf("crl error = %v, want server msg", err)
	}
}

func TestFetchCRLRejectsResponseWithoutEnvelopeMetadata(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":0,"data":{"crl_pem":"x"}}`)
	}))
	defer ts.Close()

	_, err := fetchCRL(context.Background(), ts.URL+"/cloudnet/node/api/v1/crl", "node-api-key")
	if err == nil || !strings.Contains(err.Error(), "request_id is required") {
		t.Fatalf("crl error = %v, want envelope metadata error", err)
	}
}
