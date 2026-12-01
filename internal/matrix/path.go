package matrix

import (
	"context"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/topology"
)

// Path is one all-pairs shortest-path entry.
type Path struct {
	Nodes []uint32
	Cost  float64
}

// PathMatrix computes all-pairs shortest paths from the current link matrix.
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
			out[topology.Edge{From: src, To: dst}] = Path{Nodes: p, Cost: cost}
		}
	}
	return out
}

// Collector periodically snapshots the path matrix. M1 keeps it in memory;
// M2 will publish it to etcd for all nodes to watch.
type Collector struct {
	store    *Store
	interval time.Duration

	mu     sync.RWMutex
	latest map[topology.Edge]Path
}

// NewCollector creates a local path collector.
func NewCollector(store *Store, interval time.Duration) *Collector {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	return &Collector{store: store, interval: interval}
}

// Run samples path metrics until ctx is canceled.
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

// Latest returns the newest path samples.
func (c *Collector) Latest() map[topology.Edge]Path {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[topology.Edge]Path, len(c.latest))
	for e, p := range c.latest {
		out[e] = p
	}
	return out
}
