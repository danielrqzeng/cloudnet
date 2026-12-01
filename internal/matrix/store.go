package matrix

import (
	"sync"

	"github.com/danielrqzeng/cloudnet/internal/topology"
)

// Store holds the current link metrics. M1 keeps it in memory; M2 will
// back it with etcd stats + a collector.
type Store struct {
	mu    sync.RWMutex
	edges map[topology.Edge]topology.Metrics
}

// New creates an empty matrix store.
func New() *Store {
	return &Store{edges: make(map[topology.Edge]topology.Metrics)}
}

// Seed installs an edge (typically for policy cost or tests).
func (s *Store) Seed(from, to uint32, m topology.Metrics) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.edges[topology.Edge{From: from, To: to}] = m
}

// Observe updates RTT/loss for an edge and preserves its policy cost.
func (s *Store) Observe(from, to uint32, rttMs, loss float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := topology.Edge{From: from, To: to}
	m := s.edges[e]
	m.RTTms = rttMs
	m.Loss = loss
	s.edges[e] = m
}

// Has reports whether a link measurement exists.
func (s *Store) Has(from, to uint32) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.edges[topology.Edge{From: from, To: to}]
	return ok
}

// Get returns link metrics.
func (s *Store) Get(from, to uint32) (topology.Metrics, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.edges[topology.Edge{From: from, To: to}]
	return m, ok
}

// Snapshot returns a copy of all link metrics.
func (s *Store) Snapshot() map[topology.Edge]topology.Metrics {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[topology.Edge]topology.Metrics, len(s.edges))
	for e, m := range s.edges {
		out[e] = m
	}
	return out
}

// Graph returns a snapshot graph suitable for ShortestPath.
func (s *Store) Graph() *topology.Graph {
	g := topology.New()
	for e, m := range s.Snapshot() {
		g.SetLink(e.From, e.To, m)
	}
	return g
}
