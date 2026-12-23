package appproxy

import (
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/configfile"
	"github.com/danielrqzeng/cloudnet/internal/traffic"
	"github.com/danielrqzeng/cloudnet/internal/types"
	"github.com/spf13/viper"
)

func proxyConfig(nodeID uint32, access []types.AccessCapability, services []types.ServiceCapability) {
	viper.Reset()
	viper.Set("nodeID", nodeID)
	viper.Set("cloudnet.internalTraffic", access)
	viper.Set("cloudnet.externalTraffic", services)
}

func TestProxyRegistration(t *testing.T) {
	access := []types.AccessCapability{{
		Protocol:  types.TransportQUIC,
		Direction: types.AccessBoth,
		Ports: []types.PortRange{{
			Start: 4433,
			End:   4433,
		}},
	}}
	services := []types.ServiceCapability{{
		ID:        "echo",
		Protocol:  "tcp",
		Direction: "in",
		Ports: []types.PortRange{{
			Start: 9000,
			End:   9000,
		}},
	}}
	proxyConfig(1, access, services)
	viper.Set("region", "hkg")
	viper.Set("externalIP", "203.0.113.1")
	viper.Set("internalIP", "10.0.0.1")
	listeners, err := traffic.Listeners(access)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{"transports": "quic"}
	reg, err := proxyRegistration(listeners, access, services, labels)
	if err != nil {
		t.Fatal(err)
	}
	if reg.Type != "proxy" || reg.Region != "hkg" || reg.Labels["region"] != "hkg" {
		t.Fatalf("unexpected identity: %+v", reg)
	}
	if reg.Inner.Scheme != "quic" || reg.Inner.ExternalAddr != "203.0.113.1:4433" || reg.Inner.InternalAddr != "10.0.0.1:4433" {
		t.Fatalf("unexpected inner: %+v", reg.Inner)
	}
	if len(reg.Access) != 1 || reg.Access[0].Protocol != "quic" {
		t.Fatalf("unexpected access: %+v", reg.Access)
	}
	if len(reg.Service) != 1 || reg.Service[0].Protocol != "tcp" {
		t.Fatalf("unexpected services: %+v", reg.Service)
	}
}

func TestProxyRegistrationMultipleListeners(t *testing.T) {
	access := []types.AccessCapability{
		{
			Protocol:  types.TransportQUIC,
			Direction: types.AccessBoth,
			Ports: []types.PortRange{{
				Start: 4420,
				End:   4421,
			}},
		},
		{
			Protocol:  types.NetworkTCP,
			Direction: types.AccessIn,
			Ports: []types.PortRange{{
				Start: 4422,
				End:   4422,
			}},
		},
		{
			Protocol:  types.TransportWS,
			Direction: types.AccessIn,
			Ports: []types.PortRange{{
				Start: 4423,
				End:   4423,
			}},
		},
	}
	proxyConfig(1, access, nil)
	viper.Set("externalIP", "203.0.113.1")
	viper.Set("internalIP", "10.0.0.1")
	listeners, err := traffic.Listeners(access)
	if err != nil {
		t.Fatal(err)
	}
	if len(listeners) != 4 {
		t.Fatalf("want 4 listeners, got %+v", listeners)
	}
	reg, err := proxyRegistration(listeners, access, nil, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if reg.Inner.Scheme != "quic" || reg.Inner.ExternalAddr != "203.0.113.1:4420" {
		t.Fatalf("unexpected inner: %+v", reg.Inner)
	}
	if len(reg.Access) != 3 {
		t.Fatalf("unexpected access: %+v", reg.Access)
	}
}

func TestProxyRegistrationRejectsWrongType(t *testing.T) {
	access := []types.AccessCapability{{
		Protocol:  types.TransportQUIC,
		Direction: types.AccessBoth,
		Ports: []types.PortRange{{
			Start: 4433,
			End:   4433,
		}},
	}}
	proxyConfig(1, access, nil)
	viper.Set("nodeType", "embed")
	listeners, _ := traffic.Listeners(access)
	if _, err := proxyRegistration(listeners, access, nil, map[string]string{}); err == nil {
		t.Fatal("expected wrong node type error")
	}
	proxyConfig(1, access, nil)
	listeners, _ = traffic.Listeners(access)
	if _, err := proxyRegistration(listeners, access, nil, map[string]string{}); err == nil {
		t.Fatal("expected missing advertised address error")
	}
}

func setExampleNodeEnv(t *testing.T) {
	t.Helper()
	t.Setenv("CLOUDNET_NODE_ID", "1")
	t.Setenv("CLOUDNET_NODE_NAME", "proxy-hkg-1")
	t.Setenv("CLOUDNET_NODE_TYPE", "proxy")
	t.Setenv("CLOUDNET_REGION", "hkg")
	t.Setenv("CLOUDNET_EXTERNAL_IP", "203.0.113.1")
	t.Setenv("CLOUDNET_INTERNAL_IP", "10.0.0.1")
}

func loadProxyConfig(t *testing.T, path string) {
	t.Helper()
	if err := configfile.Load(path); err != nil {
		t.Fatal(err)
	}
}

func TestExampleConfigParses(t *testing.T) {
	setExampleNodeEnv(t)
	loadProxyConfig(t, "../../../configs/proxy.yaml")
	access, err := accessCapabilities()
	if err != nil {
		t.Fatal(err)
	}
	services, err := serviceCapabilities()
	if err != nil {
		t.Fatal(err)
	}
	listeners, err := traffic.Listeners(access)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := proxyRegistration(listeners, access, services, map[string]string{"transports": "quic"}); err != nil {
		t.Fatal(err)
	}
}
