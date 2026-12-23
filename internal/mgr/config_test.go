package mgr

import (
	"context"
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

	base := ts.URL + "/cloudnet/mgr/api/v1/"
	if resp := doAPI(t, base+"config/set", "admin-token", map[string]string{"key": "unknown", "value": "1"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown put status %d", resp.StatusCode)
	}
	if resp := doAPI(t, base+"config/set", "admin-token", map[string]string{"key": types.ConfigProbeIntervalSecond, "value": "0"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid put status %d", resp.StatusCode)
	}
	if resp := doAPI(t, base+"config/set", "admin-token", map[string]string{"key": types.ConfigProbeIntervalSecond, "value": "30"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("put status %d", resp.StatusCode)
	}
	resp := doAPI(t, base+"config/get", "", map[string]string{"key": types.ConfigProbeIntervalSecond})
	var got configValue
	decodeAPIData(t, resp, &got)
	if got.Value != "30" || got.Source != "cluster" {
		t.Fatalf("get %+v", got)
	}
	if resp := doAPI(t, base+"config/delete", "admin-token", map[string]string{"key": types.ConfigProbeIntervalSecond}); resp.StatusCode != http.StatusOK {
		t.Fatalf("delete status %d", resp.StatusCode)
	}
	resp = doAPI(t, base+"config/get", "", map[string]string{"key": types.ConfigProbeIntervalSecond})
	decodeAPIData(t, resp, &got)
	if got.Source != "unset" || got.Value != "" {
		t.Fatalf("after delete %+v", got)
	}
	if resp := doAPI(t, base+"config/delete", "admin-token", map[string]string{"key": "unknown"}); resp.StatusCode != http.StatusBadRequest {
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
	if err := s.store.PutNode(context.Background(), model.NodeRegistration{ID: "proxy-300", Index: 300, Type: types.NodeTypeProxy}); err != nil {
		t.Fatal(err)
	}
	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/nodes/drain", "admin-token", map[string]any{"node": "300"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("drain status %d", resp.StatusCode)
	}
	var state drain.State
	decodeAPIData(t, resp, &state)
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
	resp, err := http.Get(ts.URL + "/cloudnet/mgr/nodes")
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
