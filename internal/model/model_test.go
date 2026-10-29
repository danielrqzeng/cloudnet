package model

import "testing"

func validRegistration() NodeRegistration {
	return NodeRegistration{
		ID:     "ep-hk-01",
		Labels: map[string]string{"region": "hk", "env": "prod"},
		Inner:  Inner{Scheme: "quic", ExternalAddr: "1.2.3.4:4433", InternalAddr: "10.0.0.5:4433"},
		Service: []ServiceCapability{
			{Scheme: "tcp", Ports: []PortRange{{20000, 20100}}},
			{Scheme: "udp", Ports: []PortRange{{40000, 40100}}, ActivePorts: []uint16{40001}},
		},
	}
}

func TestValidateRegistration(t *testing.T) {
	if err := validRegistration().Validate(); err != nil {
		t.Fatalf("valid registration rejected: %v", err)
	}
}

func TestValidateRejectsBadInput(t *testing.T) {
	cases := map[string]func(*NodeRegistration){
		"empty id":         func(r *NodeRegistration) { r.ID = "" },
		"bad inner scheme": func(r *NodeRegistration) { r.Inner.Scheme = "udp" },
		"bad addr":         func(r *NodeRegistration) { r.Inner.ExternalAddr = "1.2.3.4" },
		"bad service":      func(r *NodeRegistration) { r.Service[0].Scheme = "http" },
		"empty ports":      func(r *NodeRegistration) { r.Service[0].Ports = nil },
		"reversed range":   func(r *NodeRegistration) { r.Service[0].Ports = []PortRange{{20100, 20000}} },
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
