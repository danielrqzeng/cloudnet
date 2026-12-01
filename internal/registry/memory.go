package registry

import (
	"context"
	"sort"
	"sync"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

// Memory is a thread-safe in-memory Store for tests and single-process demos.
type Memory struct {
	mu    sync.RWMutex
	nodes map[string]model.NodeRegistration
}

// NewMemory creates an in-memory registry.
func NewMemory() *Memory {
	return &Memory{nodes: make(map[string]model.NodeRegistration)}
}

// PutNode upserts a node registration.
func (m *Memory) PutNode(_ context.Context, n model.NodeRegistration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nodes[n.ID] = n
	return nil
}

// GetNode returns a node by id.
func (m *Memory) GetNode(_ context.Context, id string) (model.NodeRegistration, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n, ok := m.nodes[id]
	if !ok {
		return model.NodeRegistration{}, ErrNotFound
	}
	return n, nil
}

// ListNodes returns nodes matching all labels.
func (m *Memory) ListNodes(_ context.Context, labels map[string]string) ([]model.NodeRegistration, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]model.NodeRegistration, 0, len(m.nodes))
	for _, n := range m.nodes {
		if n.MatchLabels(labels) {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// DeleteNode removes a node registration.
func (m *Memory) DeleteNode(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.nodes[id]; !ok {
		return ErrNotFound
	}
	delete(m.nodes, id)
	return nil
}
