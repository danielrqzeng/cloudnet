package node

import (
	"context"
	"encoding/json"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/yourorg/cloudnet/internal/model"
	"github.com/yourorg/cloudnet/internal/proxy"
)

// Discovery watches nodes/* and calls add for every other node with a public
// address. The callback is expected to be idempotent.
type Discovery struct {
	cli           *clientv3.Client
	prefix        string
	self          uint32
	selfLabels    map[string]string
	add           func(index uint32, addr string)
	addCandidates func(index uint32, cands []proxy.Candidate)
}

func NewDiscovery(cli *clientv3.Client, prefix string, self uint32, add func(uint32, string)) *Discovery {
	return &Discovery{cli: cli, prefix: prefix, self: self, add: add}
}

// NewDiscoveryCandidates enables private-first candidate selection.
func NewDiscoveryCandidates(cli *clientv3.Client, prefix string, self uint32, selfLabels map[string]string, add func(uint32, []proxy.Candidate)) *Discovery {
	return &Discovery{cli: cli, prefix: prefix, self: self, selfLabels: selfLabels, addCandidates: add}
}

func (d *Discovery) Run(ctx context.Context) {
	d.list(ctx)
	wch := d.cli.Watch(ctx, d.prefix+"/nodes/", clientv3.WithPrefix())
	for resp := range wch {
		regs := make([]model.NodeRegistration, 0, len(resp.Events))
		for _, ev := range resp.Events {
			if ev.Type == clientv3.EventTypeDelete {
				continue
			}
			var reg model.NodeRegistration
			if json.Unmarshal(ev.Kv.Value, &reg) == nil {
				regs = append(regs, reg)
			}
		}
		d.apply(regs)
	}
}

func (d *Discovery) list(ctx context.Context) {
	resp, err := d.cli.Get(ctx, d.prefix+"/nodes/", clientv3.WithPrefix())
	if err != nil {
		return
	}
	regs := make([]model.NodeRegistration, 0, len(resp.Kvs))
	for _, kv := range resp.Kvs {
		var reg model.NodeRegistration
		if json.Unmarshal(kv.Value, &reg) == nil {
			regs = append(regs, reg)
		}
	}
	d.apply(regs)
}

func (d *Discovery) apply(regs []model.NodeRegistration) {
	for _, r := range regs {
		if r.Index == 0 || r.Index == d.self || r.Inner.ExternalAddr == "" {
			continue
		}
		if d.addCandidates != nil {
			cands := candidatesFor(d.selfLabels, r)
			if len(cands) > 0 {
				d.addCandidates(r.Index, cands)
			}
			continue
		}
		d.add(r.Index, r.Inner.ExternalAddr)
	}
}

func candidatesFor(selfLabels map[string]string, reg model.NodeRegistration) []proxy.Candidate {
	var out []proxy.Candidate
	if reg.Inner.InternalAddr != "" && sameNetwork(selfLabels, reg.Labels) {
		out = append(out, proxy.Candidate{Addr: reg.Inner.InternalAddr, Scope: "private", Cost: 0})
	}
	if reg.Inner.ExternalAddr != "" {
		out = append(out, proxy.Candidate{Addr: reg.Inner.ExternalAddr, Scope: "public", Cost: 1})
	}
	return out
}

func sameNetwork(a, b map[string]string) bool {
	for _, k := range []string{"provider", "region", "network"} {
		if a[k] == "" || a[k] != b[k] {
			return false
		}
	}
	return true
}
