package registry

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

// Memory 是线程安全的内存 Registry，用于测试和单进程演示。
type Memory struct {
	mu       sync.RWMutex
	nodes    map[string]model.NodeRegistration
	tokens   map[string]uint64
	next     uint64
	watchers map[*nodeWatcher]struct{}
}

type nodeWatcher struct {
	labels map[string]string
	ch     chan NodeEvent
}

// NewMemory 创建一个内存注册表。
func NewMemory() *Memory {
	return &Memory{
		nodes:    make(map[string]model.NodeRegistration),
		tokens:   make(map[string]uint64),
		watchers: make(map[*nodeWatcher]struct{}),
	}
}

// Register 写入节点并按 ttl 自动过期。
func (m *Memory) Register(ctx context.Context, n model.NodeRegistration, ttl time.Duration) (Registration, error) {
	return m.register(ctx, n, ttl, false)
}

// Claim 按节点 ID 和类型/Index 原子接管注册。
func (m *Memory) Claim(ctx context.Context, n model.NodeRegistration, ttl time.Duration) (Registration, error) {
	return m.register(ctx, n, ttl, true)
}

func (m *Memory) register(ctx context.Context, n model.NodeRegistration, ttl time.Duration, claim bool) (Registration, error) {
	m.mu.Lock()
	if claim {
		if old, ok := m.nodes[n.ID]; ok && (old.Index != n.Index || old.Type != n.Type) {
			m.mu.Unlock()
			return nil, ErrNodeClaimed
		}
	}
	m.next++
	token := m.next
	m.nodes[n.ID] = n
	m.tokens[n.ID] = token
	m.notifyLocked(NodeEvent{Type: EventPut, Node: n})
	m.mu.Unlock()

	r := &memoryRegistration{store: m, id: n.ID, token: token, done: make(chan struct{})}
	if ttl > 0 {
		r.timer = time.AfterFunc(ttl, func() {
			m.expire(n.ID, token)
			r.finish(nil)
		})
	}
	go func() {
		select {
		case <-ctx.Done():
			_ = r.Close()
		case <-r.done:
		}
	}()
	return r, nil
}

// PutNode 插入或更新节点注册信息。
func (m *Memory) PutNode(_ context.Context, n model.NodeRegistration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.next++
	m.nodes[n.ID] = n
	m.tokens[n.ID] = m.next
	m.notifyLocked(NodeEvent{Type: EventPut, Node: n})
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
	delete(m.tokens, id)
	m.notifyLocked(NodeEvent{Type: EventDelete, Node: model.NodeRegistration{ID: id}})
	return nil
}

func (m *Memory) expire(id string, token uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tokens[id] != token {
		return
	}
	delete(m.nodes, id)
	delete(m.tokens, id)
	m.notifyLocked(NodeEvent{Type: EventDelete, Node: model.NodeRegistration{ID: id}})
}

func (m *Memory) release(id string, token uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tokens[id] != token {
		return
	}
	delete(m.nodes, id)
	delete(m.tokens, id)
	m.notifyLocked(NodeEvent{Type: EventDelete, Node: model.NodeRegistration{ID: id}})
}

// WatchNodes 先发送当前快照，再持续发送变化。
func (m *Memory) WatchNodes(ctx context.Context, labels map[string]string) (<-chan NodeEvent, error) {
	ch := make(chan NodeEvent, 64)
	w := &nodeWatcher{labels: labels, ch: ch}

	m.mu.Lock()
	snapshot := make([]NodeEvent, 0, len(m.nodes))
	for _, n := range m.nodes {
		if n.MatchLabels(labels) {
			snapshot = append(snapshot, NodeEvent{Type: EventPut, Node: n})
		}
	}
	m.watchers[w] = struct{}{}
	m.mu.Unlock()

	for _, ev := range snapshot {
		select {
		case ch <- ev:
		case <-ctx.Done():
			m.mu.Lock()
			delete(m.watchers, w)
			close(ch)
			m.mu.Unlock()
			return ch, nil
		}
	}

	go func() {
		<-ctx.Done()
		m.mu.Lock()
		delete(m.watchers, w)
		close(ch)
		m.mu.Unlock()
	}()
	return ch, nil
}

func (m *Memory) notifyLocked(ev NodeEvent) {
	for w := range m.watchers {
		if !ev.Node.MatchLabels(w.labels) {
			continue
		}
		select {
		case w.ch <- ev:
		default:
			// 慢消费者丢弃旧事件；下一次变化仍是完整节点。
		}
	}
}

type memoryRegistration struct {
	store *Memory
	id    string
	token uint64
	timer *time.Timer
	once  sync.Once
	done  chan struct{}
	mu    sync.RWMutex
	err   error
}

func (r *memoryRegistration) Close() error {
	if r.timer != nil {
		r.timer.Stop()
	}
	r.store.release(r.id, r.token)
	r.finish(nil)
	return nil
}

func (r *memoryRegistration) Done() <-chan struct{} { return r.done }

func (r *memoryRegistration) Err() error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.err
}

func (r *memoryRegistration) finish(err error) {
	r.once.Do(func() {
		r.mu.Lock()
		r.err = err
		r.mu.Unlock()
		close(r.done)
	})
}

var _ Registry = (*Memory)(nil)
