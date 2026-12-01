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

// Reporter writes this node's local link measurements to stats/{node_id}.
type Reporter struct {
	kv       KV
	prefix   string
	nodeID   uint32
	store    *Store
	paths    *PathStore
	interval time.Duration
}

// NewReporter creates a periodic matrix reporter.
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

// Run publishes local matrix snapshots periodically.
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

// KVCollector reads all stats/* and publishes topology/matrix.
type KVCollector struct {
	kv       KV
	prefix   string
	interval time.Duration
	paths    *PathStore
}

// NewCollectorKV creates an etcd matrix collector.
func NewCollectorKV(kv KV, prefix string, interval time.Duration, paths *PathStore) *KVCollector {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	return &KVCollector{kv: kv, prefix: prefix, interval: interval, paths: paths}
}

// Run collects distributed matrix snapshots.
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

// Watcher applies topology/matrix snapshots to local stores.
type Watcher struct {
	kv     KV
	prefix string
	store  *Store
	paths  *PathStore
}

// NewWatcher creates a remote matrix watcher.
func NewWatcher(kv KV, prefix string, store *Store, paths *PathStore) *Watcher {
	return &Watcher{kv: kv, prefix: prefix, store: store, paths: paths}
}

// Run watches remote matrix updates.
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
