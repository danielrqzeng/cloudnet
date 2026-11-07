package matrix

import (
	"context"
	"sync"
)

// KV is the minimal etcd-like surface used by the matrix distribution path.
// The etcd adapter lives in the registry/etcd package; tests use MemoryKV.
// PrefixWatcher is implemented by KV backends that can push prefix changes.
type PrefixWatcher interface {
	WatchPrefix(ctx context.Context, prefix string) (<-chan struct{}, error)
}

type KV interface {
	Put(ctx context.Context, key, value string) error
	Get(ctx context.Context, key string) (string, bool, error)
	List(ctx context.Context, prefix string) (map[string]string, error)
	Watch(ctx context.Context, key string) (<-chan string, error)
}

// MemoryKV is an in-process KV with latest-value watch semantics.
type MemoryKV struct {
	mu             sync.RWMutex
	values         map[string]string
	watchers       map[string][]chan string
	prefixWatchers map[string][]chan struct{}
}

func NewMemoryKV() *MemoryKV {
	return &MemoryKV{
		values: make(map[string]string), watchers: make(map[string][]chan string),
		prefixWatchers: make(map[string][]chan struct{}),
	}
}

func (m *MemoryKV) Put(_ context.Context, key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.values[key] = value
	for _, ch := range m.watchers[key] {
		select {
		case ch <- value:
		default:
			// Drop stale update; the next one carries the full snapshot.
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

func (m *MemoryKV) Get(_ context.Context, key string) (string, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.values[key]
	return v, ok, nil
}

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
