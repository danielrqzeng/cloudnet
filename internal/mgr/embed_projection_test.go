package mgr

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/controlproto"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

func TestNodeSyncTopologyIsSanitizedAndProxyPeersAreSeparate(t *testing.T) {
	_, cs, rs, ts := controlTestServer(t)
	embed := model.NodeRegistration{
		ID: "embed-200", Index: 200, Type: "embed",
		ExternalIP: "10.0.0.2", InternalIP: "10.0.1.2",
		Service: []types.ServiceCapability{{
			ID: "web", Protocol: types.TransportTCP, Direction: types.AccessIn,
			Mode: types.ServiceModeListen, Ports: []types.PortRange{{Start: 8080, End: 8080}},
		}},
		Access: []types.AccessCapability{{
			Protocol: types.TransportTCP, Direction: types.AccessIn,
			Ports: []types.PortRange{{Start: 18020, End: 18020}},
		}},
	}
	proxy := model.NodeRegistration{
		ID: "proxy-300", Index: 300, Type: "proxy",
		ExternalIP: "10.0.0.3", InternalIP: "10.0.1.3",
		Access: []types.AccessCapability{{
			Protocol: types.TransportTCP, Direction: types.AccessIn,
			Ports: []types.PortRange{{Start: 18021, End: 18021}},
		}},
	}
	for _, reg := range []model.NodeRegistration{embed, proxy} {
		if err := cs.UpsertNode(t.Context(), reg, "aa"); err != nil {
			t.Fatal(err)
		}
		if err := rs.TouchPresence(t.Context(), reg.Index, time.Minute); err != nil {
			t.Fatal(err)
		}
	}

	for _, reg := range []model.NodeRegistration{embed, proxy} {
		token, err := cs.IssueToken(t.Context(), reg.ID)
		if err != nil {
			t.Fatal(err)
		}
		resp := doAPI(t, ts.URL+"/cloudnet/node/api/v1/sync", token, controlproto.SyncRequest{})
		if resp.StatusCode != http.StatusOK {
			s := catalogBody(t, resp)
			t.Fatalf("%s sync status %d: %s", reg.ID, resp.StatusCode, s)
		}
		raw := catalogBody(t, resp)
		for _, forbidden := range []string{`"service"`, `"access"`, `"inner"`, `"external_ip"`, `"internal_ip"`, `"10.0.0.`, `"10.0.1.`, `"web"`} {
			if strings.Contains(raw, forbidden) {
				t.Fatalf("%s sync response leaked %s: %s", reg.ID, forbidden, raw)
			}
		}
		if !strings.Contains(raw, `"topology"`) {
			t.Fatalf("%s sync response missing sanitized topology: %s", reg.ID, raw)
		}
	}

	proxyToken, err := cs.IssueToken(t.Context(), proxy.ID)
	if err != nil {
		t.Fatal(err)
	}
	resp := doAPI(t, ts.URL+"/cloudnet/node/api/v1/proxy-peers", proxyToken, struct{}{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy peers status %d", resp.StatusCode)
	}
	raw := catalogBody(t, resp)
	if strings.Contains(raw, `"embed-200"`) || strings.Contains(raw, `"embed"`) {
		t.Fatalf("proxy peers leaked embed nodes: %s", raw)
	}
	if !strings.Contains(raw, `"proxy-300"`) {
		t.Fatalf("proxy peers missing proxy node: %s", raw)
	}
}
