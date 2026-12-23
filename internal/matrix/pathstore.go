package matrix

import (
	"sync"

	"github.com/danielrqzeng/cloudnet/internal/topology"
)

// PathMetrics 是一个有序节点对的端到端测量结果。
type PathMetrics struct {
	RTTms float64
	Loss  float64
}

// PathStore 保存测量得到的全对路径 RTT。
type PathStore struct {
	mu    sync.RWMutex
	paths map[topology.Edge]PathMetrics
}

// NewPathStore 创建一个空的路径指标存储。
func NewPathStore() *PathStore {
	return &PathStore{paths: make(map[topology.Edge]PathMetrics)}
}

// Observe 记录一次路径测量。
func (s *PathStore) Observe(from, to uint32, rttMs, loss float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paths[topology.Edge{
		From: from,
		To:   to,
	}] = PathMetrics{
		RTTms: rttMs,
		Loss:  loss,
	}
}

// Get 返回路径指标。
func (s *PathStore) Get(from, to uint32) (PathMetrics, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.paths[topology.Edge{
		From: from,
		To:   to,
	}]
	return m, ok
}

// Snapshot 返回所有路径指标的副本。
func (s *PathStore) Snapshot() map[topology.Edge]PathMetrics {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[topology.Edge]PathMetrics, len(s.paths))
	for e, m := range s.paths {
		out[e] = m
	}
	return out
}
