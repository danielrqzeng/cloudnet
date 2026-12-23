package matrix

import (
	"context"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/topology"
)

// Path 是一个全对最短路径条目。
type Path struct {
	Nodes []uint32
	Cost  float64
}

// PathMatrix 根据当前链路矩阵计算全对最短路径。
func (s *Store) PathMatrix() map[topology.Edge]Path {
	snap := s.Snapshot()
	nodes := make(map[uint32]struct{})
	for e := range snap {
		nodes[e.From] = struct{}{}
		nodes[e.To] = struct{}{}
	}
	g := s.Graph()
	out := make(map[topology.Edge]Path, len(nodes)*len(nodes))
	for src := range nodes {
		for dst := range nodes {
			if src == dst {
				continue
			}
			p, cost, err := g.ShortestPath(src, dst)
			if err != nil {
				continue
			}
			out[topology.Edge{
				From: src,
				To:   dst,
			}] = Path{
				Nodes: p,
				Cost:  cost,
			}
		}
	}
	return out
}

// Collector 定期对路径矩阵进行快照。M1 将其保存在内存中；
// 路径数据会发布到控制面，供所有节点使用。
type Collector struct {
	store    *Store
	interval time.Duration

	mu     sync.RWMutex
	latest map[topology.Edge]Path
}

// NewCollector 创建一个本地路径采集器。
func NewCollector(store *Store, interval time.Duration) *Collector {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	return &Collector{
		store:    store,
		interval: interval,
	}
}

// Run 采样路径指标，直到 ctx 被取消。
func (c *Collector) Run(ctx context.Context) {
	c.refresh()
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.refresh()
		}
	}
}

func (c *Collector) refresh() {
	p := c.store.PathMatrix()
	c.mu.Lock()
	c.latest = p
	c.mu.Unlock()
}

// Latest 返回最新的路径采样结果。
func (c *Collector) Latest() map[topology.Edge]Path {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[topology.Edge]Path, len(c.latest))
	for e, p := range c.latest {
		out[e] = p
	}
	return out
}
