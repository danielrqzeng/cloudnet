package embed

import (
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

func TestGatewayModeSelection(t *testing.T) {
	n := &Node{cfg: Config{ExternalTraffic: []types.ServiceCapability{{
		ID: "web-8445", Mode: types.ServiceModeCapability,
	}}}}
	if n.gatewayEnabled() {
		t.Fatal("capability-only externalTraffic must not start the gateway")
	}
	if got := listenServices(n.cfg.ExternalTraffic); len(got) != 0 {
		t.Fatalf("capability entries leaked into gateway services: %#v", got)
	}
	n.cfg.ExternalTraffic[0].Mode = types.ServiceModeListen
	if !n.gatewayEnabled() {
		t.Fatal("listen-mode externalTraffic must start the gateway")
	}
	if got := listenServices(n.cfg.ExternalTraffic); len(got) != 1 {
		t.Fatalf("expected one listen service, got %#v", got)
	}
	n.cfg.ExternalTraffic[0].Mode = ""
	if !n.gatewayEnabled() {
		t.Fatal("empty mode must keep the legacy listen behavior")
	}
}
