package matrix

import (
	"sync"

	"github.com/danielrqzeng/cloudnet/internal/topology"
)

// PathMetrics is an end-to-end measurement for one ordered node pair.
type PathMetrics struct {
	RTTms float64
	Loss  float64
}

// PathStore holds measured all-pairs path RTTs.
type PathStore struct {
	mu    sync.RWMutex
	paths map[topology.Edge]PathMetrics
}

// NewPathStore creates an empty path metric store.
func NewPathStore() *PathStore {
	return &PathStore{paths: make(map[topology.Edge]PathMetrics)}
}

// Observe records a path measurement.
func (s *PathStore) Observe(from, to uint32, rttMs, loss float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paths[topology.Edge{From: from, To: to}] = PathMetrics{RTTms: rttMs, Loss: loss}
}

// Get returns path metrics.
func (s *PathStore) Get(from, to uint32) (PathMetrics, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.paths[topology.Edge{From: from, To: to}]
	return m, ok
}

// Snapshot returns a copy of all path metrics.
func (s *PathStore) Snapshot() map[topology.Edge]PathMetrics {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[topology.Edge]PathMetrics, len(s.paths))
	for e, m := range s.paths {
		out[e] = m
	}
	return out
}
