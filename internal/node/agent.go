package node

import (
	"context"
	"encoding/json"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

// Agent registers a node with an etcd lease and keeps it alive.
type Agent struct {
	cli    *clientv3.Client
	prefix string
	reg    model.NodeRegistration
	ttl    time.Duration
}

// NewAgent creates a node registration/keepalive agent.
func NewAgent(cli *clientv3.Client, prefix string, reg model.NodeRegistration, ttl time.Duration) *Agent {
	return &Agent{cli: cli, prefix: prefix, reg: reg, ttl: ttl}
}

func (a *Agent) key() string { return a.prefix + "/nodes/" + a.reg.ID }

// Run registers the node and keeps its lease alive.
func (a *Agent) Run(ctx context.Context) error {
	b, err := json.Marshal(a.reg)
	if err != nil {
		return err
	}
	lease, err := a.cli.Grant(ctx, int64(a.ttl.Seconds()))
	if err != nil {
		return err
	}
	if _, err := a.cli.Put(ctx, a.key(), string(b), clientv3.WithLease(lease.ID)); err != nil {
		return err
	}
	ch, err := a.cli.KeepAlive(ctx, lease.ID)
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			_, _ = a.cli.Revoke(context.Background(), lease.ID)
			return ctx.Err()
		case _, ok := <-ch:
			if !ok {
				return nil
			}
		}
	}
}

// WriteStats publishes a node stats blob.
func (a *Agent) WriteStats(ctx context.Context, stats []byte) error {
	_, err := a.cli.Put(ctx, a.prefix+"/stats/"+a.reg.ID, string(stats))
	return err
}
