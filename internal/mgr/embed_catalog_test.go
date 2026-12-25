package mgr

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/controlredis"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

func catalogBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return string(raw)
}

func TestEmbedCatalogListsRegisteredAndSanitizedTopology(t *testing.T) {
	_, cs, rs, ts := controlTestServer(t)
	embeds := []model.NodeRegistration{
		{ID: "embed-online", Index: 200, Type: "embed", Region: "hkg", Description: "target",
			TagList: []string{"tts", "asr"}, ExternalIP: "10.0.0.2", InternalIP: "10.0.1.2",
			Service: []types.ServiceCapability{{ID: "web", Protocol: "tcp", Direction: "in", Mode: types.ServiceModeListen}}},
		{ID: "embed-offline", Index: 201, Type: "embed", Region: "sin", TagList: []string{"sip"}},
	}
	for _, e := range embeds {
		if err := cs.UpsertNode(t.Context(), e, "aa"); err != nil {
			t.Fatal(err)
		}
	}
	proxy := model.NodeRegistration{ID: "proxy-300", Index: 300, Type: "proxy",
		Region: "hkg", ExternalIP: "10.0.0.3", InternalIP: "10.0.1.3",
		Access: []types.AccessCapability{{Protocol: "tcp", Direction: "in", Ports: []types.PortRange{{Start: 18020, End: 18020}}}}}
	if err := cs.UpsertNode(t.Context(), proxy, "bb"); err != nil {
		t.Fatal(err)
	}
	if err := rs.TouchPresence(t.Context(), 200, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := rs.TouchPresence(t.Context(), 300, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := rs.ReplaceEdges(t.Context(), 200, []controlredis.Edge{{To: 300, RTTms: 1.2}}, time.Minute); err != nil {
		t.Fatal(err)
	}

	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/embeds/list", "admin-token", nil)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("embed list status %d", resp.StatusCode)
	}
	raw := catalogBody(t, resp)
	if strings.Contains(raw, "10.0.0") || strings.Contains(raw, "10.0.1") || strings.Contains(raw, "web") {
		t.Fatalf("embed list leaked private fields: %s", raw)
	}
	var out struct {
		Data model.EmbedList `json:"data"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data.Embeds) != 2 {
		t.Fatalf("embeds = %+v", out.Data.Embeds)
	}
	if out.Data.Embeds[0].NodeID != 200 || !out.Data.Embeds[0].Online || out.Data.Embeds[1].Online {
		t.Fatalf("embed presence = %+v", out.Data.Embeds)
	}
	if len(out.Data.Topology.Nodes) != 2 || len(out.Data.Topology.Edges) != 1 {
		t.Fatalf("topology = %+v", out.Data.Topology)
	}

	proxyToken, err := cs.IssueToken(t.Context(), proxy.ID)
	if err != nil {
		t.Fatal(err)
	}
	resp = doAPI(t, ts.URL+"/cloudnet/node/api/v1/embeds/list", proxyToken, nil)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("node embed list status %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = doAPI(t, ts.URL+"/cloudnet/node/api/v1/proxy-peers", proxyToken, nil)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("proxy peers status %d", resp.StatusCode)
	}
	vector := catalogBody(t, resp)
	if strings.Contains(vector, "embed-online") {
		t.Fatalf("proxy peers leaked embed: %s", vector)
	}
	if !strings.Contains(vector, "proxy-300") {
		t.Fatalf("proxy peers missing proxy: %s", vector)
	}

	embedToken, err := cs.IssueToken(t.Context(), embeds[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	resp = doAPI(t, ts.URL+"/cloudnet/node/api/v1/proxy-peers", embedToken, nil)
	if resp.StatusCode != http.StatusForbidden {
		resp.Body.Close()
		t.Fatalf("embed proxy-peers status %d", resp.StatusCode)
	}
	resp.Body.Close()
}
