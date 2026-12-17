package mgr

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/drain"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

func TestConfigAPIRejectsUnknownAndInvalid(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	store := config.New(matrix.NewMemoryKV(), "/cloudnet")
	s.SetConfig(store)

	if resp := doJSON(t, http.MethodPut, ts.URL+"/api/v1/config/unknown", "admin-token", configValue{Value: "1"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown put status %d", resp.StatusCode)
	}
	if resp := doJSON(t, http.MethodPut, ts.URL+"/api/v1/config/"+types.ConfigProbeIntervalSecond, "admin-token", configValue{Value: "0"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid put status %d", resp.StatusCode)
	}
	if resp := doJSON(t, http.MethodPut, ts.URL+"/api/v1/config/"+types.ConfigProbeIntervalSecond, "admin-token", configValue{Value: "30"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("put status %d", resp.StatusCode)
	}
	resp := doJSON(t, http.MethodGet, ts.URL+"/api/v1/config/"+types.ConfigProbeIntervalSecond, "", nil)
	var got configValue
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Value != "30" || got.Source != "cluster" {
		t.Fatalf("get %+v", got)
	}
	if resp := doJSON(t, http.MethodDelete, ts.URL+"/api/v1/config/"+types.ConfigProbeIntervalSecond, "admin-token", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("delete status %d", resp.StatusCode)
	}
	resp = doJSON(t, http.MethodGet, ts.URL+"/api/v1/config/"+types.ConfigProbeIntervalSecond, "", nil)
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Source != "unset" || got.Value != "" {
		t.Fatalf("after delete %+v", got)
	}
	if resp := doJSON(t, http.MethodDelete, ts.URL+"/api/v1/config/unknown", "admin-token", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown delete status %d", resp.StatusCode)
	}
}

func TestDrainDefaultFromConfig(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	s.SetDrain(configstore.NewMemoryKV(), "/cloudnet")
	s.SetConfig(config.New(matrix.NewMemoryKV(), "/cloudnet"))
	if err := s.config.Put(context.Background(), types.ConfigDrainDefaultSecond, "600"); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutNode(context.Background(), model.NodeRegistration{ID: "endpoint-3", Index: 3, Type: types.NodeTypeEndpoint}); err != nil {
		t.Fatal(err)
	}
	resp := doJSON(t, http.MethodPost, ts.URL+"/api/v1/nodes/3/drain", "admin-token", map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("drain status %d", resp.StatusCode)
	}
	var state drain.State
	if err := json.NewDecoder(resp.Body).Decode(&state); err != nil {
		t.Fatal(err)
	}
	if state.GraceSeconds != 600 {
		t.Fatalf("grace %d", state.GraceSeconds)
	}
}

func TestNodesPageUsesDrainDefaultFromConfig(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	s.SetConfig(config.New(matrix.NewMemoryKV(), "/cloudnet"))
	if err := s.config.Put(context.Background(), types.ConfigDrainDefaultSecond, "600"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(ts.URL + "/nodes")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `data-drain-default="600"`) {
		t.Fatalf("nodes page missing default: %s", body)
	}
}
