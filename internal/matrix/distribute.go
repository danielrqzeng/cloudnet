package matrix

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/topology"
)

const (
	statsSuffix  = "/stats/"
	matrixSuffix = "/topology/matrix"
)

// Reporter 将本节点的本地链路测量写入 stats/{node_id}。
type Reporter struct {
	kv       KV
	prefix   string
	nodeID   uint32
	store    *Store
	paths    *PathStore
	interval time.Duration
}

// NewReporter 创建一个周期性矩阵上报器。
func NewReporter(kv KV, prefix string, nodeID uint32, store *Store, interval time.Duration, paths ...*PathStore) *Reporter {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	r := &Reporter{kv: kv, prefix: prefix, nodeID: nodeID, store: store, interval: interval}
	if len(paths) > 0 {
		r.paths = paths[0]
	}
	return r
}

// Run 定期发布本地矩阵快照。
func (r *Reporter) Run(ctx context.Context) {
	r.publish(ctx)
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.publish(ctx)
		}
	}
}

func (r *Reporter) publish(ctx context.Context) {
	snap := r.store.Export()
	if r.paths != nil {
		snap.Paths = r.paths.Export()
	}
	snap.Version = time.Now().UnixNano()
	b, err := json.Marshal(snap)
	if err != nil {
		return
	}
	_ = r.kv.Put(ctx, fmt.Sprintf("%s%s%d", r.prefix, statsSuffix, r.nodeID), string(b))
}

// KVCollector 读取所有 stats/* 并发布 topology/matrix。
type KVCollector struct {
	kv       KV
	prefix   string
	interval time.Duration
	paths    *PathStore
}

// NewCollectorKV 创建一个 etcd 矩阵采集器。
func NewCollectorKV(kv KV, prefix string, interval time.Duration, paths *PathStore) *KVCollector {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	return &KVCollector{kv: kv, prefix: prefix, interval: interval, paths: paths}
}

// Run 采集分布式矩阵快照。
func (c *KVCollector) Run(ctx context.Context) {
	c.refresh(ctx)
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.refresh(ctx)
		}
	}
}

func (c *KVCollector) refresh(ctx context.Context) {
	all, err := c.kv.List(ctx, c.prefix+statsSuffix)
	if err != nil {
		return
	}
	merged := New()
	mergedPaths := NewPathStore()
	for _, raw := range all {
		var snap Snapshot
		if json.Unmarshal([]byte(raw), &snap) != nil {
			continue
		}
		for _, l := range snap.Links {
			merged.Seed(l.From, l.To, topology.Metrics{
				RTTms: l.RTTms, Loss: l.Loss, Jitter: l.Jitter, Cost: l.Cost,
			})
		}
		for _, p := range snap.Paths {
			mergedPaths.Observe(p.From, p.To, p.RTTms, p.Loss)
		}
	}
	if c.paths != nil {
		for e, m := range c.paths.Snapshot() {
			mergedPaths.Observe(e.From, e.To, m.RTTms, m.Loss)
		}
	}
	out := merged.Export()
	out.Version = time.Now().UnixNano()
	out.Paths = mergedPaths.Export()
	b, err := json.Marshal(out)
	if err != nil {
		return
	}
	_ = c.kv.Put(ctx, c.prefix+matrixSuffix, string(b))
}

// Watcher 将 topology/matrix 快照应用到本地存储。
type Watcher struct {
	kv     KV
	prefix string
	store  *Store
	paths  *PathStore
}

// NewWatcher 创建一个远程矩阵监听器。
func NewWatcher(kv KV, prefix string, store *Store, paths *PathStore) *Watcher {
	return &Watcher{kv: kv, prefix: prefix, store: store, paths: paths}
}

// Run 监听远程矩阵更新。
func (w *Watcher) Run(ctx context.Context) {
	ch, err := w.kv.Watch(ctx, w.prefix+matrixSuffix)
	if err != nil {
		return
	}
	for raw := range ch {
		var snap Snapshot
		if json.Unmarshal([]byte(raw), &snap) != nil {
			continue
		}
		w.store.Replace(snap.Links)
		if w.paths != nil {
			w.paths.Replace(snap.Paths)
		}
	}
}
