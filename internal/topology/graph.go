package topology

import (
	"container/heap"
	"errors"
	"math"
	"sync"
)

var (
	ErrNoPath      = errors.New("no path")
	ErrTooManyHops = errors.New("too many hops")
)

const MaxHops = 8

type Metrics struct {
	RTTms  float64
	Loss   float64
	Jitter float64
	Cost   float64 // policy weight, preserved across probe updates
}

func (m Metrics) Weight() float64 {
	return m.RTTms + m.Loss*1000 + m.Jitter*0.5 + m.Cost
}

type Edge struct {
	From uint32
	To   uint32
}

type Graph struct {
	mu    sync.RWMutex
	links map[Edge]Metrics
}

func New() *Graph {
	return &Graph{links: make(map[Edge]Metrics)}
}

func (g *Graph) SetLink(from, to uint32, m Metrics) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.links[Edge{from, to}] = m
}

func (g *Graph) RemoveLink(from, to uint32) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.links, Edge{from, to})
}

func (g *Graph) Metrics(from, to uint32) (Metrics, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	m, ok := g.links[Edge{from, to}]
	return m, ok
}

// Nodes returns all node ids that appear in the current edges.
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

// ShortestPath returns the node sequence including src and dst.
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
	heap.Push(pq, item{node: src, dist: 0})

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
				heap.Push(pq, item{node: next.to, dist: nd})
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

func (pq priorityQueue) Len() int           { return len(pq) }
func (pq priorityQueue) Less(i, j int) bool { return pq[i].dist < pq[j].dist }
func (pq priorityQueue) Swap(i, j int)      { pq[i], pq[j] = pq[j], pq[i] }
func (pq *priorityQueue) Push(x any)        { *pq = append(*pq, x.(item)) }
func (pq *priorityQueue) Pop() any {
	old := *pq
	n := len(old)
	it := old[n-1]
	*pq = old[:n-1]
	return it
}

// ShortestPathAvoiding computes a path that does not traverse blocked nodes.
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
