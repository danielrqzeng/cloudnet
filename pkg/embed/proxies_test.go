package embed

import (
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

func TestProxyEndpointsFromRegistration(t *testing.T) {
	reg := model.NodeRegistration{
		ID: "proxy-300", Index: 300, Type: types.NodeTypeProxy,
		InternalIP: "10.0.0.3",
		Inner:      model.Inner{Scheme: types.TransportQUIC, InternalAddr: "10.0.0.3:18020"},
		Access: []types.AccessCapability{
			{Protocol: types.TransportTCP, Direction: "both", Ports: []types.PortRange{{Start: 18021, End: 18021}}},
			{Protocol: types.TransportTCP, Direction: "out", Ports: []types.PortRange{{Start: 18022, End: 18022}}},
			{Protocol: types.TransportWS, Direction: "in", Ports: []types.PortRange{{Start: 18023, End: 18023}}},
		},
	}
	eps := proxyEndpointsFromRegistration(reg)
	if len(eps) != 3 {
		t.Fatalf("endpoints = %+v", eps)
	}
	if eps[0].Scheme != types.TransportQUIC || eps[0].Addr != "10.0.0.3:18020" {
		t.Fatalf("inner endpoint = %+v", eps[0])
	}
	if eps[1].Scheme != types.TransportTCP || eps[1].Addr != "10.0.0.3:18021" {
		t.Fatalf("tcp access endpoint = %+v", eps[1])
	}
	if eps[2].Scheme != types.TransportWS || eps[2].Addr != "10.0.0.3:18023" {
		t.Fatalf("ws access endpoint = %+v", eps[2])
	}
}

func TestProxyLinkEndpointsUsesConfiguredFallback(t *testing.T) {
	n := &Node{cfg: Config{ProxyTransport: types.TransportTCP, ProxyIngress: "127.0.0.1:17000"}}
	eps := n.proxyLinkEndpoints(t.Context())
	if len(eps) != 1 || eps[0].Scheme != types.TransportTCP || eps[0].Addr != "127.0.0.1:17000" {
		t.Fatalf("fallback endpoint = %+v", eps)
	}
}
