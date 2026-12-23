// Package configstore 是配置中心的存储抽象。
//
// 它只承诺 CloudNet 实际需要的键值语义：读写、前缀列举和单键监听。
// 租约作为可选的 LeaseKV 能力单独暴露，供拓扑等需要自动过期的数据使用；
// 事务、选举等后端特有能力仍不进入通用接口。
package configstore

import (
	"context"
	"sync"
)

// KV 是配置中心使用的最小键值接口。
//
// Watch 在订阅时先发送当前值（如果存在），之后发送每次变化；
// 删除会发送空字符串，调用方应把空值视为“不存在”。
type KV interface {
	Put(ctx context.Context, key, value string) error
	Get(ctx context.Context, key string) (string, bool, error)
	Delete(ctx context.Context, key string) error
	List(ctx context.Context, prefix string) (map[string]string, error)
	Watch(ctx context.Context, key string) (<-chan string, error)
}

// MemoryKV 是进程内实现，用于测试和单进程演示。
type MemoryKV struct {
	mu        sync.RWMutex
	values    map[string]string
	watchers  map[string][]chan string
	leases    map[int64]*memoryLease
	leaseOf   map[string]int64
	nextLease int64
}

// NewMemoryKV 创建一个内存 KV。
func NewMemoryKV() *MemoryKV {
	return &MemoryKV{
		values:   make(map[string]string),
		watchers: make(map[string][]chan string),
		leases:   make(map[int64]*memoryLease),
		leaseOf:  make(map[string]int64),
	}
}

// Put 存储一个值并通知监听者。
func (m *MemoryKV) Put(_ context.Context, key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.values[key] = value
	// 普通 Put 会解除键与旧租约的绑定。
	delete(m.leaseOf, key)
	m.notifyLocked(key, value)
	return nil
}

// Get 返回一个值。
func (m *MemoryKV) Get(_ context.Context, key string) (string, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.values[key]
	return v, ok, nil
}

// Delete 删除一个键并通知监听者空值。
func (m *MemoryKV) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.values, key)
	delete(m.leaseOf, key)
	m.notifyLocked(key, "")
	return nil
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

// notifyLocked 在持有写锁时把最新值推给监听者；慢消费者丢弃旧值，
// 下一次更新会携带完整值。
func (m *MemoryKV) notifyLocked(key, value string) {
	for _, ch := range m.watchers[key] {
		select {
		case ch <- value:
		default:
		}
	}
}

var _ KV = (*MemoryKV)(nil)
