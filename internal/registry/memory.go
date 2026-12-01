package registry

import (
	"context"
	"sort"
	"sync"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

// Memory 是线程安全的内存 Store，用于测试和单进程演示。
type Memory struct {
	mu    sync.RWMutex
	nodes map[string]model.NodeRegistration
}

// NewMemory 创建一个内存注册表。
func NewMemory() *Memory {
	return &Memory{nodes: make(map[string]model.NodeRegistration)}
}

// PutNode 插入或更新节点注册信息。
func (m *Memory) PutNode(_ context.Context, n model.NodeRegistration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nodes[n.ID] = n
	return nil
}

// GetNode 按 id 返回节点。
func (m *Memory) GetNode(_ context.Context, id string) (model.NodeRegistration, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n, ok := m.nodes[id]
	if !ok {
		return model.NodeRegistration{}, ErrNotFound
	}
	return n, nil
}

// ListNodes 返回匹配所有标签的节点。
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

// DeleteNode 删除节点注册信息。
func (m *Memory) DeleteNode(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.nodes[id]; !ok {
		return ErrNotFound
	}
	delete(m.nodes, id)
	return nil
}
