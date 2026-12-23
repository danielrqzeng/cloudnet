package topology

import (
	"container/heap"
	"errors"
	"math"
	"sync"
)

var (
	// ErrNoPath 表示两个节点之间不存在路由。
	ErrNoPath = errors.New("no path")
	// ErrTooManyHops 表示路由超过了 MaxHops。
	ErrTooManyHops = errors.New("too many hops")
)

// MaxHops 限定源路由长度和帧 TTL。
const MaxHops = 8

// Metrics 是一条有向边的代价输入。
type Metrics struct {
	// RTTms 是以毫秒计的实测往返时延。
	RTTms float64
	// Loss 是实测丢包率。
	Loss float64
	// Jitter 是以毫秒计的实测抖动。
	Jitter float64
	// Cost 是在探测更新间保留的策略权重。
	Cost float64
}

// Weight 综合时延、丢包、抖动和策略代价。
func (m Metrics) Weight() float64 {
	return m.RTTms + m.Loss*1000 + m.Jitter*0.5 + m.Cost
}

// Edge 是一条有向图边。
type Edge struct {
	// From 是源节点 ID。
	From uint32
	// To 是目的节点 ID。
	To uint32
}

// Graph 存储有向边度量。
type Graph struct {
	mu    sync.RWMutex
	links map[Edge]Metrics
}

// New 创建一个空图。
func New() *Graph {
	return &Graph{links: make(map[Edge]Metrics)}
}

// SetLink 插入或更新一条有向边。
func (g *Graph) SetLink(from, to uint32, m Metrics) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.links[Edge{from, to}] = m
}

// RemoveLink 删除一条有向边。
func (g *Graph) RemoveLink(from, to uint32) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.links, Edge{from, to})
}

// Metrics 返回一条有向边的度量。
func (g *Graph) Metrics(from, to uint32) (Metrics, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	m, ok := g.links[Edge{from, to}]
	return m, ok
}

// Nodes 返回当前边中出现的所有节点 ID。
func (g *Graph) Nodes() []uint32 {
	g.mu.RLock()
	defer g.mu.RUnlock()
	set := make(map[uint32]struct{})
	for e := range g.links {
		set[e.From] = struct{}{}
		set[e.To] = struct{}{}
	}
	out := make([]uint32, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	return out
}

func (g *Graph) adjacency() map[uint32][]struct {
	to uint32
	w  float64
} {
	g.mu.RLock()
	defer g.mu.RUnlock()
	adj := make(map[uint32][]struct {
		to uint32
		w  float64
	})
	for e, m := range g.links {
		adj[e.From] = append(adj[e.From], struct {
			to uint32
			w  float64
		}{e.To, m.Weight()})
	}
	return adj
}

// ShortestPath 返回包含 src 和 dst 的节点序列。
func (g *Graph) ShortestPath(src, dst uint32) ([]uint32, float64, error) {
	if src == dst {
		return []uint32{src}, 0, nil
	}
	adj := g.adjacency()
	dist := make(map[uint32]float64)
	hops := make(map[uint32]int)
	prev := make(map[uint32]uint32)
	dist[src] = 0
	hops[src] = 0

	pq := &priorityQueue{}
	heap.Init(pq)
	heap.Push(pq, item{
		node: src,
		dist: 0,
	})

	visited := make(map[uint32]bool)
	for pq.Len() > 0 {
		cur := heap.Pop(pq).(item)
		if visited[cur.node] {
			continue
		}
		visited[cur.node] = true
		if cur.node == dst {
			break
		}
		for _, next := range adj[cur.node] {
			if visited[next.to] {
				continue
			}
			nd := cur.dist + next.w
			if old, ok := dist[next.to]; !ok || nd < old {
				if hops[cur.node]+1 > MaxHops {
					continue
				}
				dist[next.to] = nd
				hops[next.to] = hops[cur.node] + 1
				prev[next.to] = cur.node
				heap.Push(pq, item{
					node: next.to,
					dist: nd,
				})
			}
		}
	}

	if _, ok := dist[dst]; !ok || math.IsInf(dist[dst], 0) {
		return nil, 0, ErrNoPath
	}
	path := []uint32{dst}
	for cur := dst; cur != src; {
		p, ok := prev[cur]
		if !ok {
			return nil, 0, ErrNoPath
		}
		path = append(path, p)
		cur = p
	}
	for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
		path[i], path[j] = path[j], path[i]
	}
	return path, dist[dst], nil
}

type item struct {
	node uint32
	dist float64
}

type priorityQueue []item

// Len 实现 heap.Interface。
func (pq priorityQueue) Len() int { return len(pq) }

// Less 实现 heap.Interface。
func (pq priorityQueue) Less(i, j int) bool { return pq[i].dist < pq[j].dist }

// Swap 实现 heap.Interface。
func (pq priorityQueue) Swap(i, j int) { pq[i], pq[j] = pq[j], pq[i] }

// Push 实现 heap.Interface。
func (pq *priorityQueue) Push(x any) { *pq = append(*pq, x.(item)) }

// Pop 实现 heap.Interface。
func (pq *priorityQueue) Pop() any {
	old := *pq
	n := len(old)
	it := old[n-1]
	*pq = old[:n-1]
	return it
}

// ShortestPathAvoiding 计算一条不经过阻塞节点的路径。
func (g *Graph) ShortestPathAvoiding(src, dst uint32, blocked map[uint32]bool) ([]uint32, float64, error) {
	if len(blocked) == 0 {
		return g.ShortestPath(src, dst)
	}
	g.mu.RLock()
	filtered := New()
	for e, m := range g.links {
		if blocked[e.From] || blocked[e.To] {
			continue
		}
		filtered.links[e] = m
	}
	g.mu.RUnlock()
	return filtered.ShortestPath(src, dst)
}
