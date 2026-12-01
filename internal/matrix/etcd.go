package matrix

import (
	"context"
	"fmt"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/client/v3/concurrency"
)

// EtcdKV adapts an etcd client to the matrix KV interface.
type EtcdKV struct {
	cli *clientv3.Client
}

// NewEtcdKV wraps an etcd client as a matrix KV.
func NewEtcdKV(cli *clientv3.Client) *EtcdKV { return &EtcdKV{cli: cli} }

// Put stores a value in etcd.
func (e *EtcdKV) Put(ctx context.Context, key, value string) error {
	_, err := e.cli.Put(ctx, key, value)
	return err
}

// Get returns a value from etcd.
func (e *EtcdKV) Get(ctx context.Context, key string) (string, bool, error) {
	resp, err := e.cli.Get(ctx, key)
	if err != nil {
		return "", false, err
	}
	if len(resp.Kvs) == 0 {
		return "", false, nil
	}
	return string(resp.Kvs[0].Value), true, nil
}

// List returns keys under a prefix.
func (e *EtcdKV) List(ctx context.Context, prefix string) (map[string]string, error) {
	resp, err := e.cli.Get(ctx, prefix, clientv3.WithPrefix())
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(resp.Kvs))
	for _, kv := range resp.Kvs {
		out[string(kv.Key)] = string(kv.Value)
	}
	return out, nil
}

// WatchPrefix signals changes under a prefix.
func (e *EtcdKV) WatchPrefix(ctx context.Context, prefix string) (<-chan struct{}, error) {
	ch := make(chan struct{}, 1)
	wch := e.cli.Watch(ctx, prefix, clientv3.WithPrefix())
	go func() {
		defer close(ch)
		for wresp := range wch {
			if len(wresp.Events) == 0 {
				continue
			}
			select {
			case ch <- struct{}{}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, nil
}

// Watch streams value changes for a key.
func (e *EtcdKV) Watch(ctx context.Context, key string) (<-chan string, error) {
	ch := make(chan string, 8)
	resp, err := e.cli.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	if len(resp.Kvs) > 0 {
		ch <- string(resp.Kvs[0].Value)
	}
	wch := e.cli.Watch(ctx, key)
	go func() {
		defer close(ch)
		for wresp := range wch {
			for _, ev := range wresp.Events {
				if ev.Type == clientv3.EventTypeDelete {
					continue
				}
				select {
				case ch <- string(ev.Kv.Value):
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return ch, nil
}

// EtcdCollector is elected through etcd and publishes topology/matrix while
// it holds leadership.
type EtcdCollector struct {
	cli      *clientv3.Client
	prefix   string
	interval time.Duration
	paths    *PathStore
}

// NewEtcdCollector creates a leader-elected matrix collector.
func NewEtcdCollector(cli *clientv3.Client, prefix string, interval time.Duration, paths *PathStore) *EtcdCollector {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	return &EtcdCollector{cli: cli, prefix: prefix, interval: interval, paths: paths}
}

// Run collects matrix data until ctx is canceled.
func (c *EtcdCollector) Run(ctx context.Context) {
	kv := NewEtcdKV(c.cli)
	for {
		if ctx.Err() != nil {
			return
		}
		session, err := concurrency.NewSession(c.cli, concurrency.WithTTL(10))
		if err != nil {
			return
		}
		election := concurrency.NewElection(session, c.prefix+"/collector")
		id := fmt.Sprintf("collector-%d", time.Now().UnixNano())
		if err := election.Campaign(ctx, id); err != nil {
			_ = session.Close()
			return
		}
		cctx, cancel := context.WithCancel(ctx)
		go NewCollectorKV(kv, c.prefix, c.interval, c.paths).Run(cctx)

		select {
		case <-ctx.Done():
			cancel()
			_ = session.Close()
			return
		case <-session.Done():
			cancel()
		}
	}
}
