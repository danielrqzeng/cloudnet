package node

import (
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
)

func TestDiscoveryApply(t *testing.T) {
	got := map[uint32]string{}
	d := NewDiscovery(nil, "/cloudnet", 1, func(index uint32, addr string) {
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
	self := map[string]string{"provider": "aliyun", "region": "cn-hangzhou", "network": "vpc-1"}
	var got []proxy.Candidate
	d := NewDiscoveryCandidates(nil, "/cloudnet", 1, self, func(index uint32, cands []proxy.Candidate) {
		got = cands
	})
	d.apply([]model.NodeRegistration{{
		ID: "peer", Index: 2,
		Labels: map[string]string{"provider": "aliyun", "region": "cn-hangzhou", "network": "vpc-1"},
		Inner:  model.Inner{ExternalAddr: "47.1.2.3:4433", InternalAddr: "10.0.0.2:4433"},
	}})
	if len(got) != 2 || got[0].Scope != "private" || got[1].Scope != "public" {
		t.Fatalf("got %+v", got)
	}

	got = nil
	d.apply([]model.NodeRegistration{{
		ID: "peer2", Index: 3,
		Labels: map[string]string{"provider": "aliyun", "region": "cn-hangzhou", "network": "vpc-2"},
		Inner:  model.Inner{ExternalAddr: "47.1.2.4:4433", InternalAddr: "10.0.1.2:4433"},
	}})
	if len(got) != 1 || got[0].Scope != "public" {
		t.Fatalf("cross-vpc got %+v", got)
	}

	got = nil
	d.apply([]model.NodeRegistration{{
		ID: "peer3", Index: 4,
		Labels: map[string]string{
			"provider": "aliyun", "region": "cn-hangzhou", "network": "vpc-1",
			"transports": "both",
		},
		Inner: model.Inner{ExternalAddr: "47.1.2.5:4433", InternalAddr: "10.0.0.3:4433"},
	}})
	if len(got) != 4 {
		t.Fatalf("dual transport got %+v", got)
	}
	hasTCP := false
	for _, c := range got {
		if c.Transport == "tcp" {
			hasTCP = true
		}
	}
	if !hasTCP {
		t.Fatalf("missing tcp candidate: %+v", got)
	}
}

func TestDiscoveryWebSocket(t *testing.T) {
	var got []proxy.Candidate
	d := NewDiscoveryCandidates(nil, "/cloudnet", 1, nil, func(index uint32, cands []proxy.Candidate) {
		got = cands
	})
	d.apply([]model.NodeRegistration{{
		ID: "ws-peer", Index: 5,
		Labels: map[string]string{"transports": "ws"},
		Inner:  model.Inner{Scheme: "ws", WSExternalAddr: "47.1.2.6:8443"},
	}})
	if len(got) != 1 || got[0].Transport != "ws" || got[0].Addr != "47.1.2.6:8443" {
		t.Fatalf("got %+v", got)
	}
}

func TestDiscoveryRegional(t *testing.T) {
	self := map[string]string{"provider": "aliyun", "region": "pk", "network": "vpc-pk"}
	var got []proxy.Candidate
	d := NewDiscoveryCandidates(nil, "/cloudnet", 1, self, func(index uint32, cands []proxy.Candidate) {
		got = append(got, cands...)
	})
	mk := func(index uint32, id, region string, transit bool) model.NodeRegistration {
		labels := map[string]string{"provider": "aliyun", "region": region, "network": "vpc-" + region}
		if transit {
			labels["transit"] = "true"
		}
		return model.NodeRegistration{
			ID: id, Index: index, Labels: labels,
			Inner: model.Inner{ExternalAddr: "47.1.2.1:4433"},
		}
	}
	d.apply([]model.NodeRegistration{
		mk(2, "pk-peer", "pk", false),
		mk(3, "hk-peer", "hk", false),
		mk(4, "sg-transit", "sg", true),
	})
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}

	got = nil
	d.apply([]model.NodeRegistration{
		mk(3, "hk-peer", "hk", false),
	})
	if len(got) != 0 {
		t.Fatalf("remote non-transit should be skipped: %+v", got)
	}
}

func TestDiscoveryRemove(t *testing.T) {
	var removed uint32
	d := NewDiscoveryCandidatesWithRemove(nil, "/cloudnet", 1, nil,
		func(uint32, []proxy.Candidate) {},
		func(index uint32) { removed = index })
	d.apply([]model.NodeRegistration{{
		ID: "peer", Index: 7,
		Inner: model.Inner{ExternalAddr: "47.1.2.7:4433"},
	}})
	d.removeKey("/cloudnet/nodes/peer")
	if removed != 7 {
		t.Fatalf("removed %d", removed)
	}
}
