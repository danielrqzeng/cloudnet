package node

import (
	"context"
	"encoding/json"
	"strings"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/types"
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
	remove        func(index uint32)
	known         map[string]uint32
}

// NewDiscovery creates a simple peer discovery watcher.
func NewDiscovery(cli *clientv3.Client, prefix string, self uint32, add func(uint32, string)) *Discovery {
	return &Discovery{cli: cli, prefix: prefix, self: self, add: add}
}

// NewDiscoveryCandidates enables private-first candidate selection.
func NewDiscoveryCandidates(cli *clientv3.Client, prefix string, self uint32, selfLabels map[string]string, add func(uint32, []proxy.Candidate)) *Discovery {
	return NewDiscoveryCandidatesWithRemove(cli, prefix, self, selfLabels, add, nil)
}

// NewDiscoveryCandidatesWithRemove creates a candidate watcher with removal callbacks.
func NewDiscoveryCandidatesWithRemove(cli *clientv3.Client, prefix string, self uint32, selfLabels map[string]string, add func(uint32, []proxy.Candidate), remove func(uint32)) *Discovery {
	return &Discovery{
		cli: cli, prefix: prefix, self: self, selfLabels: selfLabels,
		addCandidates: add, remove: remove, known: make(map[string]uint32),
	}
}

// Run watches registrations until ctx is canceled.
func (d *Discovery) Run(ctx context.Context) {
	d.list(ctx)
	wch := d.cli.Watch(ctx, d.prefix+"/nodes/", clientv3.WithPrefix())
	for resp := range wch {
		regs := make([]model.NodeRegistration, 0, len(resp.Events))
		for _, ev := range resp.Events {
			if ev.Type == clientv3.EventTypeDelete {
				d.removeKey(string(ev.Kv.Key))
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

func (d *Discovery) removeKey(key string) {
	id := strings.TrimPrefix(key, d.prefix+"/nodes/")
	if id == "" || id == key {
		return
	}
	idx, ok := d.known[id]
	if !ok {
		return
	}
	delete(d.known, id)
	if d.remove != nil {
		d.remove(idx)
	}
}

func (d *Discovery) apply(regs []model.NodeRegistration) {
	for _, r := range regs {
		if d.known != nil {
			d.known[r.ID] = r.Index
		}
		if r.Index == 0 || r.Index == d.self {
			continue
		}
		if r.Inner.ExternalAddr == "" && r.Inner.InternalAddr == "" &&
			r.Inner.WSExternalAddr == "" && r.Inner.WSInternalAddr == "" {
			continue
		}
		if !d.allow(r.Labels) {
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

func (d *Discovery) allow(peerLabels map[string]string) bool {
	// No region configured: preserve the old connect-all behavior.
	if d.selfLabels["region"] == "" {
		return true
	}
	if sameRegion(d.selfLabels, peerLabels) {
		return true
	}
	return peerLabels["transit"] == "true"
}

func sameRegion(a, b map[string]string) bool {
	if a["region"] == "" || b["region"] == "" {
		return false
	}
	if a["provider"] != "" && b["provider"] != "" && a["provider"] != b["provider"] {
		return false
	}
	return a["region"] == b["region"]
}

func candidatesFor(selfLabels map[string]string, reg model.NodeRegistration) []proxy.Candidate {
	transports := transportsFor(reg.Labels["transports"])
	var out []proxy.Candidate
	add := func(addr, scope string, cost float64) {
		if addr == "" {
			return
		}
		for _, tr := range transports {
			out = append(out, proxy.Candidate{Addr: addr, Scope: scope, Transport: tr, Cost: cost})
		}
	}
	if reg.Inner.InternalAddr != "" && sameNetwork(selfLabels, reg.Labels) {
		add(reg.Inner.InternalAddr, "private", 0)
	}
	add(reg.Inner.ExternalAddr, "public", 1)
	if reg.Inner.WSInternalAddr != "" && sameNetwork(selfLabels, reg.Labels) {
		out = append(out, proxy.Candidate{Addr: reg.Inner.WSInternalAddr, Scope: "private", Transport: types.TransportWS, Cost: 0})
	}
	if reg.Inner.WSExternalAddr != "" {
		out = append(out, proxy.Candidate{Addr: reg.Inner.WSExternalAddr, Scope: "public", Transport: types.TransportWS, Cost: 1})
	}
	return out
}

func transportsFor(label string) []string {
	hasQ, hasT, hasWS := false, false, false
	for _, part := range strings.Split(label, ",") {
		switch strings.TrimSpace(part) {
		case types.TransportQUIC:
			hasQ = true
		case types.TransportTCP:
			hasT = true
		case types.TransportBoth:
			hasQ, hasT = true, true
		case types.TransportAll:
			hasQ, hasT, hasWS = true, true, true
		case types.TransportWS:
			hasWS = true
		}
	}
	var out []string
	if hasQ {
		out = append(out, types.TransportQUIC)
	}
	if hasT {
		out = append(out, types.TransportTCP)
	}
	if len(out) == 0 && !hasWS {
		return []string{types.TransportQUIC}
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
