package model

import (
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

func validRegistration() NodeRegistration {
	return NodeRegistration{
		ID: "ep-hk-01",
		Labels: map[string]string{
			"region": "hk",
			"env":    "prod",
		},
		Inner: Inner{
			Scheme:       "quic",
			ExternalAddr: "1.2.3.4:4433",
			InternalAddr: "10.0.0.5:4433",
		},
		Service: []types.ServiceCapability{
			{
				ID:        "tcp-20000",
				Protocol:  "tcp",
				Direction: "in",
				Ports: []types.PortRange{{
					Start: 20000,
					End:   20100,
				}},
			},
			{
				ID:        "udp-40000",
				Protocol:  "udp",
				Direction: "out",
				Ports: []types.PortRange{{
					Start: 40000,
					End:   40100,
				}},
			},
			{
				ID:        "http-8080",
				Protocol:  "http",
				Direction: "in",
				Ports: []types.PortRange{{
					Start: 8080,
					End:   8080,
				}},
			},
		},
		Access: []types.AccessCapability{{
			Protocol:  "quic",
			Direction: "in",
			BindIP:    "10.0.0.5",
			Ports: []types.PortRange{{
				Start: 4433,
				End:   4433,
			}},
		}},
	}
}

func TestValidateRegistration(t *testing.T) {
	if err := validRegistration().Validate(); err != nil {
		t.Fatalf("valid registration rejected: %v", err)
	}
}

func TestValidateRejectsBadInput(t *testing.T) {
	cases := map[string]func(*NodeRegistration){
		"empty id":           func(r *NodeRegistration) { r.ID = "" },
		"bad inner scheme":   func(r *NodeRegistration) { r.Inner.Scheme = "udp" },
		"bad addr":           func(r *NodeRegistration) { r.Inner.ExternalAddr = "1.2.3.4" },
		"bad service":        func(r *NodeRegistration) { r.Service[0].Protocol = "icmp" },
		"missing service id": func(r *NodeRegistration) { r.Service[0].ID = "" },
		"bad service id":     func(r *NodeRegistration) { r.Service[0].ID = "Bad ID" },
		"duplicate service id": func(r *NodeRegistration) {
			r.Service[1].ID = r.Service[0].ID
		},
		"bad direction": func(r *NodeRegistration) { r.Service[0].Direction = "sideways" },
		"empty ports":   func(r *NodeRegistration) { r.Service[0].Ports = nil },
		"reversed range": func(r *NodeRegistration) {
			r.Service[0].Ports = []types.PortRange{{
				Start: 20100,
				End:   20000,
			}}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := validRegistration()
			mutate(&r)
			if err := r.Validate(); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestMatchLabels(t *testing.T) {
	r := validRegistration()
	if !r.MatchLabels(map[string]string{"region": "hk"}) {
		t.Fatal("expected match")
	}
	if r.MatchLabels(map[string]string{"region": "deu"}) {
		t.Fatal("expected no match")
	}
	if !r.MatchLabels(nil) {
		t.Fatal("empty filter should match")
	}
}

func TestValidateRejectsHTTP3(t *testing.T) {
	r := validRegistration()
	r.Access = []types.AccessCapability{{
		Protocol:  "http3",
		Direction: "in",
		Ports: []types.PortRange{{
			Start: 5443,
			End:   5443,
		}},
	}}
	if err := r.Validate(); err == nil {
		t.Fatal("http3 must be rejected")
	}
}

func TestValidateRejectsHTTP2(t *testing.T) {
	r := validRegistration()
	r.Access = []types.AccessCapability{{
		Protocol:  "http2",
		Direction: "in",
		Ports: []types.PortRange{{
			Start: 5443,
			End:   5443,
		}},
	}}
	if err := r.Validate(); err == nil {
		t.Fatal("http2 must be rejected")
	}
}

func TestValidateRejectsBadBindIP(t *testing.T) {
	r := validRegistration()
	r.Access[0].BindIP = "not-an-ip"
	if err := r.Validate(); err == nil {
		t.Fatal("invalid bindIP must be rejected")
	}
	r = validRegistration()
	r.Access[0] = types.AccessCapability{
		Protocol:  "quic",
		Direction: "out",
		BindIP:    "10.0.0.5",
	}
	if err := r.Validate(); err == nil {
		t.Fatal("bindIP on out direction must be rejected")
	}
}

func TestValidateAcceptsUDPAccess(t *testing.T) {
	r := validRegistration()
	r.Access = []types.AccessCapability{{
		Protocol:  "udp",
		Direction: "in",
		Ports: []types.PortRange{{
			Start: 20000,
			End:   20100,
		}},
	}}
	if err := r.Validate(); err != nil {
		t.Fatalf("udp access rejected: %v", err)
	}
	if !r.AllowsInbound("udp") {
		t.Fatal("udp should be an inbound access protocol")
	}
}

func TestExpandPorts(t *testing.T) {
	got := ExpandPorts([]types.PortRange{{
		Start: 18010,
		End:   18012,
	}, {
		Start: 18020,
		End:   18020,
	}})
	want := []uint16{18010, 18011, 18012, 18020}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestServiceModeSeparatesCapabilityFromGateway(t *testing.T) {
	capability := NodeRegistration{
		ID: "embed-target", Index: 201, Type: types.NodeTypeEmbed,
		Inner: Inner{Scheme: types.TransportQUIC, ExternalAddr: "127.0.0.1:4433"},
		Service: []types.ServiceCapability{{
			ID: "web-8445", Protocol: types.ServiceHTTP, Direction: types.AccessIn,
			Mode: types.ServiceModeCapability, Ports: []types.PortRange{{Start: 8445, End: 8445}},
		}},
	}
	if err := capability.Validate(); err != nil {
		t.Fatalf("capability registration invalid: %v", err)
	}
	if capability.IsGateway() || !capability.HasServiceCapability() {
		t.Fatalf("capability-only node classified wrong: gateway=%v capability=%v", capability.IsGateway(), capability.HasServiceCapability())
	}
	listen := capability
	listen.Service = append([]types.ServiceCapability(nil), capability.Service...)
	listen.Service[0].Mode = types.ServiceModeListen
	if !listen.IsGateway() {
		t.Fatal("listen-mode service must classify as a gateway")
	}
	listen.Service[0].Mode = "bad"
	if err := listen.Validate(); err == nil {
		t.Fatal("invalid service mode must be rejected")
	}
}

func TestServiceModeDefaultsToListen(t *testing.T) {
	r := validRegistration()
	r.Type = types.NodeTypeEmbed
	r.Access = nil
	for i := range r.Service {
		r.Service[i].Mode = ""
	}
	if !r.IsGateway() {
		t.Fatal("legacy externalTraffic without mode should keep listen semantics")
	}
}
