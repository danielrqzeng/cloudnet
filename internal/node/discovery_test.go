package node

import (
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

func TestDiscoveryApply(t *testing.T) {
	got := map[uint32]string{}
	d := NewDiscovery(nil, 1, func(index uint32, addr string) {
		got[index] = addr
	})
	d.apply([]model.NodeRegistration{
		{ID: "self", Index: 1, Inner: model.Inner{ExternalAddr: "1.1.1.1:4433"}},
		{ID: "peer", Index: 2, Inner: model.Inner{ExternalAddr: "2.2.2.2:4433"}},
		{ID: "passive", Index: 3, Inner: model.Inner{ExternalAddr: ""}},
		{ID: "unindexed", Index: 0, Inner: model.Inner{ExternalAddr: "4.4.4.4:4433"}},
	})
	if len(got) != 1 || got[2] != "2.2.2.2:4433" {
		t.Fatalf("got %+v", got)
	}
}

func TestDiscoveryCandidates(t *testing.T) {
	var got []proxy.Candidate
	d := NewDiscoveryCandidates(nil, 1, func(index uint32, cands []proxy.Candidate) {
		got = cands
	})
	d.apply([]model.NodeRegistration{{
		ID:    "peer",
		Index: 2,
		Inner: model.Inner{
			Scheme:       "quic",
			ExternalAddr: "47.1.2.3:4433",
			InternalAddr: "10.0.0.2:4433",
		},
	}})
	if len(got) != 2 || got[0].Scope != "private" || got[1].Scope != "public" || got[0].Transport != "quic" {
		t.Fatalf("got %+v", got)
	}

	got = nil
	d.apply([]model.NodeRegistration{{
		ID:    "tcp-peer",
		Index: 3,
		Inner: model.Inner{
			Scheme:       "tcp",
			ExternalAddr: "47.1.2.4:4433",
		},
	}})
	if len(got) != 1 || got[0].Transport != "tcp" || got[0].Scope != "public" {
		t.Fatalf("tcp got %+v", got)
	}
}

func TestDiscoveryWebSocket(t *testing.T) {
	var got []proxy.Candidate
	d := NewDiscoveryCandidates(nil, 1, func(index uint32, cands []proxy.Candidate) {
		got = cands
	})
	d.apply([]model.NodeRegistration{{
		ID:    "ws-peer",
		Index: 5,
		Inner: model.Inner{Scheme: "ws", WSExternalAddr: "47.1.2.6:8443"},
	}})
	if len(got) != 1 || got[0].Transport != "ws" || got[0].Addr != "47.1.2.6:8443" {
		t.Fatalf("got %+v", got)
	}
}

func TestDiscoveryDoesNotFilterByRegion(t *testing.T) {
	var got uint32
	d := NewDiscoveryCandidates(nil, 1, func(index uint32, _ []proxy.Candidate) {
		got += index
	})
	d.apply([]model.NodeRegistration{
		{ID: "local", Index: 2, Type: "proxy", Region: "pk", Inner: model.Inner{Scheme: "quic", ExternalAddr: "47.1.2.1:4433"}},
		{ID: "remote", Index: 3, Type: "proxy", Region: "hk", Inner: model.Inner{Scheme: "quic", ExternalAddr: "47.1.2.2:4433"}},
		{ID: "other", Index: 4, Type: "proxy", Region: "sg", Inner: model.Inner{Scheme: "quic", ExternalAddr: "47.1.2.3:4433"}},
	})
	if got != 9 {
		t.Fatalf("index sum = %d", got)
	}
}

func TestDiscoveryRemove(t *testing.T) {
	var removed uint32
	d := NewDiscoveryCandidatesWithRemove(nil, 1,
		func(uint32, []proxy.Candidate) {},
		func(index uint32) { removed = index })
	d.apply([]model.NodeRegistration{{
		ID:    "peer",
		Index: 7,
		Inner: model.Inner{ExternalAddr: "47.1.2.7:4433"},
	}})
	d.removeID("peer")
	if removed != 7 {
		t.Fatalf("removed %d", removed)
	}
}

func TestDiscoverySkipsNonProxyNodes(t *testing.T) {
	got := map[uint32]string{}
	d := NewDiscovery(nil, 1, func(index uint32, addr string) {
		got[index] = addr
	})
	d.apply([]model.NodeRegistration{
		{ID: "embed-a", Index: 2, Type: "embed", Inner: model.Inner{ExternalAddr: "2.2.2.2:18080"}},
		{ID: "mgr", Index: 3, Type: "mgr", Inner: model.Inner{ExternalAddr: "3.3.3.3:8443"}},
		{ID: "proxy", Index: 4, Type: "proxy", Inner: model.Inner{ExternalAddr: "4.4.4.4:4433"}},
	})
	if len(got) != 1 || got[4] != "4.4.4.4:4433" {
		t.Fatalf("got %+v", got)
	}
}

func TestDiscoveryRespectsInboundAccess(t *testing.T) {
	var got []proxy.Candidate
	d := NewDiscoveryCandidates(nil, 1, func(_ uint32, cands []proxy.Candidate) {
		got = cands
	})
	d.apply([]model.NodeRegistration{{
		ID:    "quic-only",
		Index: 2,
		Inner: model.Inner{ExternalAddr: "47.1.2.8:4433"},
		Access: []types.AccessCapability{{
			Protocol:  "quic",
			Direction: "in",
			Ports:     []types.PortRange{{Start: 4433, End: 4433}},
		}},
	}})
	if len(got) != 1 || got[0].Transport != "quic" {
		t.Fatalf("got %+v", got)
	}
}

func TestDiscoveryLegacyFallbackPrefersPrivate(t *testing.T) {
	var got []proxy.Candidate
	d := NewDiscoveryCandidates(nil, 1, func(_ uint32, cands []proxy.Candidate) {
		got = cands
	})
	d.apply([]model.NodeRegistration{{
		ID:     "peer",
		Index:  2,
		Type:   "proxy",
		Region: "cn-hangzhou",
		Inner: model.Inner{
			Scheme:       "quic",
			ExternalAddr: "47.1.2.9:4433",
			InternalAddr: "10.0.0.9:4433",
		},
	}})
	if len(got) != 2 || got[0].Scope != "private" || got[1].Scope != "public" {
		t.Fatalf("got %+v", got)
	}
}

func TestDiscoveryFiltersWebSocketAccess(t *testing.T) {
	var got []proxy.Candidate
	d := NewDiscoveryCandidates(nil, 1, func(_ uint32, cands []proxy.Candidate) {
		got = cands
	})
	d.apply([]model.NodeRegistration{{
		ID:    "quic-only",
		Index: 2,
		Inner: model.Inner{ExternalAddr: "47.1.2.10:4433", WSExternalAddr: "47.1.2.10:8443"},
		Access: []types.AccessCapability{{
			Protocol:  "quic",
			Direction: "in",
			Ports:     []types.PortRange{{Start: 4433, End: 4433}},
		}},
	}})
	if len(got) != 1 || got[0].Transport != "quic" {
		t.Fatalf("got %+v", got)
	}
}

func TestDiscoveryBuildsCandidatesFromAccess(t *testing.T) {
	var got []proxy.Candidate
	d := NewDiscoveryCandidates(nil, 1, func(_ uint32, cands []proxy.Candidate) {
		got = cands
	})
	d.apply([]model.NodeRegistration{{
		ID:         "peer",
		Index:      2,
		Type:       "proxy",
		Region:     "cn-hangzhou",
		InternalIP: "10.0.0.2",
		ExternalIP: "47.1.2.3",
		Access: []types.AccessCapability{
			{Protocol: "quic", Direction: "in", Ports: []types.PortRange{{Start: 18020, End: 18022}}},
			{Protocol: "tcp", Direction: "both", Ports: []types.PortRange{{Start: 18010, End: 18010}}},
			{Protocol: "udp", Direction: "in", Ports: []types.PortRange{{Start: 20000, End: 20001}}},
		},
	}})
	if len(got) != 8 {
		t.Fatalf("got %+v", got)
	}
	private := 0
	seen := map[string]bool{}
	for _, c := range got {
		seen[c.Transport+"|"+c.Addr] = true
		if c.Scope == "private" {
			private++
		}
	}
	if private != 4 {
		t.Fatalf("private candidates = %d, got %+v", private, got)
	}
	for _, want := range []string{
		"quic|10.0.0.2:18020", "quic|47.1.2.3:18022",
		"tcp|10.0.0.2:18010", "tcp|47.1.2.3:18010",
	} {
		if !seen[want] {
			t.Fatalf("missing %s in %+v", want, got)
		}
	}
}

func TestDiscoveryDoesNotSkipInternalIP(t *testing.T) {
	var got []proxy.Candidate
	d := NewDiscoveryCandidates(nil, 1, func(_ uint32, cands []proxy.Candidate) {
		got = cands
	})
	d.apply([]model.NodeRegistration{{
		ID:         "peer",
		Index:      2,
		Type:       "proxy",
		InternalIP: "10.0.9.2",
		ExternalIP: "47.1.2.4",
		Access: []types.AccessCapability{{
			Protocol:  "quic",
			Direction: "in",
			Ports:     []types.PortRange{{Start: 18020, End: 18021}},
		}},
	}})
	if len(got) != 4 {
		t.Fatalf("got %+v", got)
	}
	for _, c := range got {
		if c.Scope != "private" && c.Scope != "public" {
			t.Fatalf("unexpected scope: %+v", got)
		}
	}
}
