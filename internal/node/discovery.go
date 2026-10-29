package node

import (
	"context"
	"encoding/json"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/yourorg/cloudnet/internal/model"
)

// Discovery watches nodes/* and calls add for every other node with a public
// address. The callback is expected to be idempotent.
type Discovery struct {
	cli    *clientv3.Client
	prefix string
	self   uint32
	add    func(index uint32, addr string)
}

func NewDiscovery(cli *clientv3.Client, prefix string, self uint32, add func(uint32, string)) *Discovery {
	return &Discovery{cli: cli, prefix: prefix, self: self, add: add}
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
		d.add(r.Index, r.Inner.ExternalAddr)
	}
}
