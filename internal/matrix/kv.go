package matrix

import (
	"context"
	"sync"
)

// KV 是矩阵分发路径使用的最小类 etcd 接口。
// etcd 适配器位于 registry/etcd 包中；测试使用 MemoryKV。
// PrefixWatcher 由能够推送前缀变化的 KV 后端实现。
type PrefixWatcher interface {
	WatchPrefix(ctx context.Context, prefix string) (<-chan struct{}, error)
}

// KV 是矩阵分发使用的最小键值存储。
type KV interface {
	Put(ctx context.Context, key, value string) error
	Get(ctx context.Context, key string) (string, bool, error)
	List(ctx context.Context, prefix string) (map[string]string, error)
	Watch(ctx context.Context, key string) (<-chan string, error)
}

// MemoryKV 是一个进程内 KV，具有最新值监听语义。
type MemoryKV struct {
	mu             sync.RWMutex
	values         map[string]string
	watchers       map[string][]chan string
	prefixWatchers map[string][]chan struct{}
}

// NewMemoryKV 创建一个内存 KV。
func NewMemoryKV() *MemoryKV {
	return &MemoryKV{
		values: make(map[string]string), watchers: make(map[string][]chan string),
		prefixWatchers: make(map[string][]chan struct{}),
	}
}

// Put 存储一个值并通知监听者。
func (m *MemoryKV) Put(_ context.Context, key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.values[key] = value
	for _, ch := range m.watchers[key] {
		select {
		case ch <- value:
		default:
			// 丢弃过期更新；下一次更新会携带完整快照。
		}
	}
	for prefix, ws := range m.prefixWatchers {
		if len(key) >= len(prefix) && key[:len(prefix)] == prefix {
			for _, ch := range ws {
				select {
				case ch <- struct{}{}:
				default:
				}
			}
		}
	}
	return nil
}

// WatchPrefix 通知某个前缀下的变化。
func (m *MemoryKV) WatchPrefix(ctx context.Context, prefix string) (<-chan struct{}, error) {
	ch := make(chan struct{}, 1)
	m.mu.Lock()
	m.prefixWatchers[prefix] = append(m.prefixWatchers[prefix], ch)
	m.mu.Unlock()
	go func() {
		<-ctx.Done()
		m.mu.Lock()
		ws := m.prefixWatchers[prefix]
		for i, w := range ws {
			if w == ch {
				m.prefixWatchers[prefix] = append(ws[:i], ws[i+1:]...)
				break
			}
		}
		close(ch)
		m.mu.Unlock()
	}()
	return ch, nil
}

// Get 返回一个值。
func (m *MemoryKV) Get(_ context.Context, key string) (string, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.values[key]
	return v, ok, nil
}

// List 返回某个前缀下的所有键。
func (m *MemoryKV) List(_ context.Context, prefix string) (map[string]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]string)
	for k, v := range m.values {
		if len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			out[k] = v
		}
	}
	return out, nil
}

// Watch 以流的方式返回某个键的值变化。
func (m *MemoryKV) Watch(ctx context.Context, key string) (<-chan string, error) {
	ch := make(chan string, 1)
	m.mu.Lock()
	m.watchers[key] = append(m.watchers[key], ch)
	if cur, ok := m.values[key]; ok {
		select {
		case ch <- cur:
		default:
		}
	}
	m.mu.Unlock()
	go func() {
		<-ctx.Done()
		m.mu.Lock()
		ws := m.watchers[key]
		for i, w := range ws {
			if w == ch {
				m.watchers[key] = append(ws[:i], ws[i+1:]...)
				break
			}
		}
		close(ch)
		m.mu.Unlock()
	}()
	return ch, nil
}
