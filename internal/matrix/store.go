package matrix

import (
	"sync"

	"github.com/danielrqzeng/cloudnet/internal/topology"
)

// Store 保存当前的链路指标，由节点探测与控制面同步驱动。
type Store struct {
	mu    sync.RWMutex
	edges map[topology.Edge]topology.Metrics
}

// New 创建一个空的矩阵存储。
func New() *Store {
	return &Store{edges: make(map[topology.Edge]topology.Metrics)}
}

// Seed 安装一条边（通常用于策略代价或测试）。
func (s *Store) Seed(from, to uint32, m topology.Metrics) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.edges[topology.Edge{
		From: from,
		To:   to,
	}] = m
}

// Observe 更新一条边的 RTT/丢包率，并保留其策略代价。
func (s *Store) Observe(from, to uint32, rttMs, loss float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := topology.Edge{
		From: from,
		To:   to,
	}
	m := s.edges[e]
	m.RTTms = rttMs
	m.Loss = loss
	s.edges[e] = m
}

// Has 报告是否存在链路测量数据。
func (s *Store) Has(from, to uint32) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.edges[topology.Edge{
		From: from,
		To:   to,
	}]
	return ok
}

// Get 返回链路指标。
func (s *Store) Get(from, to uint32) (topology.Metrics, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.edges[topology.Edge{
		From: from,
		To:   to,
	}]
	return m, ok
}

// Snapshot 返回所有链路指标的副本。
func (s *Store) Snapshot() map[topology.Edge]topology.Metrics {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[topology.Edge]topology.Metrics, len(s.edges))
	for e, m := range s.edges {
		out[e] = m
	}
	return out
}

// Graph 返回适合 ShortestPath 使用的快照图。
func (s *Store) Graph() *topology.Graph {
	g := topology.New()
	for e, m := range s.Snapshot() {
		g.SetLink(e.From, e.To, m)
	}
	return g
}
