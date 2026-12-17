package matrix

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/topology"
)

const (
	// matrixPrefix 是每个节点发布“本节点 -> 邻居”有向边的键前缀。
	// 完整键形如 /cloudnet/topology/matrix/{from}/{to}。
	matrixPrefix = "/topology/matrix/"
	// pathPrefix 是端到端路径测量键前缀，结构与 matrixPrefix 相同。
	pathPrefix = "/topology/paths/"
	// matrixKey 是旧的聚合矩阵键，只由 mgr 的可选采集器写入。
	matrixKey = "/topology/matrix"
	// edgeMaxAge 是无租约 KV 的兜底有效期。etcd/MemoryKV 支持租约时，
	// 节点键挂在 TTL=3*探测间隔 的租约上，崩溃后由后端自动删除；
	// 只有不支持租约的后端才需要读取方按 Updated 过滤。
	edgeMaxAge = 30 * time.Second
)

// edgeValue 是 topology/matrix/{from}/{to} 的值。
type edgeValue struct {
	From uint32 `json:"from"`
	To   uint32 `json:"to"`
	// RTTms、Loss、Jitter 和 Cost 是本节点观测到的有向链路指标。
	RTTms  float64 `json:"rtt_ms"`
	Loss   float64 `json:"loss"`
	Jitter float64 `json:"jitter"`
	Cost   float64 `json:"cost"`
	// Updated 是本次发布的 UnixNano 时间戳，用于过滤崩溃节点的残留边。
	Updated int64 `json:"updated"`
}

// pathValue 是 topology/paths/{from}/{to} 的值。
type pathValue struct {
	From    uint32  `json:"from"`
	To      uint32  `json:"to"`
	RTTms   float64 `json:"rtt_ms"`
	Loss    float64 `json:"loss"`
	Updated int64   `json:"updated"`
}

// Reporter 将本节点的本地链路测量写成独立的 /topology/matrix/{from}/{to} 键。
// 每个节点只写 from=自己 的边；键挂在 TTL=3*探测间隔 的租约上，
// 正常退出 Revoke，崩溃后由后端自动删除。
type Reporter struct {
	kv     KV
	prefix string
	nodeID uint32
	store  *Store
	paths  *PathStore

	mu       sync.Mutex
	interval time.Duration
	leaseTTL time.Duration
	wake     chan struct{}
	version  uint64

	// lease/grantedTTL/published 只由 Run 所在的 goroutine 访问。
	lease      configstore.Lease
	grantedTTL time.Duration
	// published 记录本节点写过的键，用于删除已消失的边和退出清理。
	published map[string]struct{}
}

// NewReporter 创建一个周期性矩阵上报器。
func NewReporter(kv KV, prefix string, nodeID uint32, store *Store, interval time.Duration, paths ...*PathStore) *Reporter {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	r := &Reporter{
		kv:        kv,
		prefix:    prefix,
		nodeID:    nodeID,
		store:     store,
		interval:  interval,
		leaseTTL:  3 * interval,
		wake:      make(chan struct{}),
		published: make(map[string]struct{}),
	}
	if len(paths) > 0 {
		r.paths = paths[0]
	}
	return r
}

// SetInterval 修改发布和租约周期，并立即唤醒 Run 重新申请租约。
// 周期变化必须重授 lease：KeepAliveOnce 不会改变既有租约的 TTL。
func (r *Reporter) SetInterval(d time.Duration) {
	if d <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if d == r.interval {
		return
	}
	r.interval = d
	r.leaseTTL = 3 * d
	r.version++
	close(r.wake)
	r.wake = make(chan struct{})
}

func (r *Reporter) settings() (time.Duration, time.Duration, <-chan struct{}, uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.interval, r.leaseTTL, r.wake, r.version
}

// Run 定期发布本地有向边，退出时删除本节点写过的键。
func (r *Reporter) Run(ctx context.Context) {
	version := r.publishVersion(ctx)
	for {
		interval, _, wake, current := r.settings()
		// publish 期间 SetInterval 可能已经发生；立即用新周期重新发布并重授租约。
		if current != version {
			version = r.publishVersion(ctx)
			continue
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			r.clear()
			return
		case <-wake:
			timer.Stop()
			version = r.publishVersion(ctx)
		case <-timer.C:
			version = r.publishVersion(ctx)
		}
	}
}

func (r *Reporter) publishVersion(ctx context.Context) uint64 {
	_, _, _, version := r.settings()
	r.publish(ctx)
	return version
}

// acquireLease 为本次上报申请租约；后端不支持租约时退回普通 Put。
func (r *Reporter) acquireLease(ctx context.Context, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	lk, ok := r.kv.(configstore.LeaseKV)
	if !ok {
		return
	}
	lease, err := lk.Grant(ctx, ttl)
	if err != nil {
		r.lease = nil
		r.grantedTTL = 0
		return
	}
	r.lease = lease
	r.grantedTTL = ttl
}

// put 优先写租约键；租约失效时退回普通 Put，下一轮重新申请租约。
func (r *Reporter) put(ctx context.Context, key, value string) {
	if r.lease != nil {
		if err := r.lease.Put(ctx, key, value); err == nil {
			return
		}
		r.lease = nil
		r.grantedTTL = 0
	}
	_ = r.kv.Put(ctx, key, value)
}

func (r *Reporter) publish(ctx context.Context) {
	_, ttl, _, _ := r.settings()
	// 周期变化后旧租约的 TTL 不会自行变大，必须撤销并按新 TTL 重授。
	if r.lease != nil && r.grantedTTL != ttl {
		old := r.lease
		r.lease = nil
		r.grantedTTL = 0
		_ = old.Revoke(ctx)
	}
	if r.lease != nil {
		if err := r.lease.KeepAliveOnce(ctx); err != nil {
			r.lease = nil
			r.grantedTTL = 0
		}
	}
	if r.lease == nil {
		r.acquireLease(ctx, ttl)
	}
	now := time.Now().UnixNano()
	current := make(map[string]struct{})
	if r.store != nil {
		for _, l := range r.store.Export().Links {
			if l.From != r.nodeID {
				continue
			}
			key := fmt.Sprintf("%s%s%d/%d", r.prefix, matrixPrefix, l.From, l.To)
			b, err := json.Marshal(edgeValue{
				From:    l.From,
				To:      l.To,
				RTTms:   l.RTTms,
				Loss:    l.Loss,
				Jitter:  l.Jitter,
				Cost:    l.Cost,
				Updated: now,
			})
			if err != nil {
				continue
			}
			r.put(ctx, key, string(b))
			current[key] = struct{}{}
		}
	}
	if r.paths != nil {
		for _, p := range r.paths.Export() {
			if p.From != r.nodeID {
				continue
			}
			key := fmt.Sprintf("%s%s%d/%d", r.prefix, pathPrefix, p.From, p.To)
			b, err := json.Marshal(pathValue{
				From:    p.From,
				To:      p.To,
				RTTms:   p.RTTms,
				Loss:    p.Loss,
				Updated: now,
			})
			if err != nil {
				continue
			}
			r.put(ctx, key, string(b))
			current[key] = struct{}{}
		}
	}
	for key := range r.published {
		if _, ok := current[key]; !ok {
			_ = r.kv.Delete(ctx, key)
		}
	}
	r.published = current
}

// clear 在退出时删除本节点发布的键。调用方 context 已取消，所以用
// 独立的短超时 context，避免清理被取消信号吞掉。
func (r *Reporter) clear() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// Revoke 会一次删除挂在租约上的所有键；失败时再逐键删除兜底。
	if r.lease != nil {
		if err := r.lease.Revoke(ctx); err == nil {
			return
		}
	}
	for key := range r.published {
		_ = r.kv.Delete(ctx, key)
	}
}

// KVCollector 可选地把 per-edge 键合并成旧的 /topology/matrix 单键，
// 便于 mgr/调试工具读取。数据面节点不依赖它。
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
	return &KVCollector{
		kv:       kv,
		prefix:   prefix,
		interval: interval,
		paths:    paths,
	}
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
	merged, mergedPaths := c.load(ctx)
	out := merged.Export()
	out.Version = time.Now().UnixNano()
	out.Paths = mergedPaths.Export()
	b, err := json.Marshal(out)
	if err != nil {
		return
	}
	_ = c.kv.Put(ctx, c.prefix+matrixKey, string(b))
}

// load 读取所有 per-edge 键，并合成一个内存矩阵。
func (c *KVCollector) load(ctx context.Context) (*Store, *PathStore) {
	merged := New()
	mergedPaths := NewPathStore()
	if all, err := c.kv.List(ctx, c.prefix+matrixPrefix); err == nil {
		for _, raw := range all {
			var e edgeValue
			if json.Unmarshal([]byte(raw), &e) != nil || e.From == 0 || e.To == 0 {
				continue
			}
			merged.Seed(e.From, e.To, topology.Metrics{
				RTTms:  e.RTTms,
				Loss:   e.Loss,
				Jitter: e.Jitter,
				Cost:   e.Cost,
			})
		}
	}
	if all, err := c.kv.List(ctx, c.prefix+pathPrefix); err == nil {
		for _, raw := range all {
			var p pathValue
			if json.Unmarshal([]byte(raw), &p) != nil || p.From == 0 || p.To == 0 {
				continue
			}
			mergedPaths.Observe(p.From, p.To, p.RTTms, p.Loss)
		}
	}
	if c.paths != nil {
		for e, m := range c.paths.Snapshot() {
			mergedPaths.Observe(e.From, e.To, m.RTTms, m.Loss)
		}
	}
	return merged, mergedPaths
}

// Watcher 周期性读取 topology/matrix/* 和 topology/paths/*，应用到本地存储。
// 它不依赖 mgr 或任何单点采集器。
type Watcher struct {
	kv       KV
	prefix   string
	store    *Store
	paths    *PathStore
	interval time.Duration
}

// NewWatcher 创建一个远程矩阵监听器。interval 可选，默认 2 秒。
func NewWatcher(kv KV, prefix string, store *Store, paths *PathStore, interval ...time.Duration) *Watcher {
	d := 2 * time.Second
	if len(interval) > 0 && interval[0] > 0 {
		d = interval[0]
	}
	return &Watcher{
		kv:       kv,
		prefix:   prefix,
		store:    store,
		paths:    paths,
		interval: d,
	}
}

// Run 周期性拉取远程拓扑；节点退出后其键被删除，下一轮自然消失。
func (w *Watcher) Run(ctx context.Context) {
	w.refresh(ctx)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.refresh(ctx)
		}
	}
}

func (w *Watcher) refresh(ctx context.Context) {
	now := time.Now()
	// 支持租约的后端由 TTL 自动删除键，Updated 只是无租约后端的兜底，
	// 不能再按固定 30 秒过滤，否则探测间隔较大的正常边会被误删。
	_, leaseBacked := w.kv.(configstore.LeaseKV)
	all, err := w.kv.List(ctx, w.prefix+matrixPrefix)
	if err != nil {
		// etcd 短暂不可用时保留上一版矩阵，不要清空选路数据。
		return
	}
	links := make([]LinkMetric, 0, len(all))
	for _, raw := range all {
		var e edgeValue
		if json.Unmarshal([]byte(raw), &e) != nil || e.From == 0 || e.To == 0 {
			continue
		}
		// 无租约后端才用 Updated 兜底。
		if !leaseBacked && e.Updated > 0 && now.Sub(time.Unix(0, e.Updated)) > edgeMaxAge {
			continue
		}
		links = append(links, LinkMetric{
			From:   e.From,
			To:     e.To,
			RTTms:  e.RTTms,
			Loss:   e.Loss,
			Jitter: e.Jitter,
			Cost:   e.Cost,
		})
	}
	w.store.Replace(links)
	if w.paths == nil {
		return
	}
	all, err = w.kv.List(ctx, w.prefix+pathPrefix)
	if err != nil {
		return
	}
	paths := make([]PathMetric, 0, len(all))
	for _, raw := range all {
		var p pathValue
		if json.Unmarshal([]byte(raw), &p) != nil || p.From == 0 || p.To == 0 {
			continue
		}
		if !leaseBacked && p.Updated > 0 && now.Sub(time.Unix(0, p.Updated)) > edgeMaxAge {
			continue
		}
		paths = append(paths, PathMetric{From: p.From, To: p.To, RTTms: p.RTTms, Loss: p.Loss})
	}
	w.paths.Replace(paths)
}

// NewEdgeValue 测试辅助：编码一条边值。
func NewEdgeValue(from, to uint32, m topology.Metrics) string {
	b, _ := json.Marshal(edgeValue{
		From: from, To: to,
		RTTms: m.RTTms, Loss: m.Loss, Jitter: m.Jitter, Cost: m.Cost,
		Updated: time.Now().UnixNano(),
	})
	return string(b)
}
