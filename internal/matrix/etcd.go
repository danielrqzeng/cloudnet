package matrix

import (
	"context"
	"fmt"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/client/v3/concurrency"
)

// EtcdKV 将 etcd 客户端适配为矩阵 KV 接口。
type EtcdKV struct {
	cli *clientv3.Client
}

// NewEtcdKV 将 etcd 客户端包装为矩阵 KV。
func NewEtcdKV(cli *clientv3.Client) *EtcdKV { return &EtcdKV{cli: cli} }

// Put 在 etcd 中存储一个值。
func (e *EtcdKV) Put(ctx context.Context, key, value string) error {
	_, err := e.cli.Put(ctx, key, value)
	return err
}

// Get 从 etcd 返回一个值。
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

// List 返回某个前缀下的键。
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

// WatchPrefix 通知某个前缀下的变化。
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

// Watch 以流的方式返回某个键的值变化。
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

// EtcdCollector 通过 etcd 选举产生，并在持有领导权期间发布 topology/matrix。
type EtcdCollector struct {
	cli      *clientv3.Client
	prefix   string
	interval time.Duration
	paths    *PathStore
}

// NewEtcdCollector 创建一个基于领导选举的矩阵采集器。
func NewEtcdCollector(cli *clientv3.Client, prefix string, interval time.Duration, paths *PathStore) *EtcdCollector {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	return &EtcdCollector{cli: cli, prefix: prefix, interval: interval, paths: paths}
}

// Run 采集矩阵数据，直到 ctx 被取消。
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
