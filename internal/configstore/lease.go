package configstore

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ErrLeaseExpired 表示租约已经过期，不能再写入键。
var ErrLeaseExpired = errors.New("lease expired")

// Lease 是可选的租约能力。键挂在租约上以后，只要租约不再续期，
// 后端会在 TTL 到期时自动删除这些键；正常退出可以主动 Revoke。
//
// KV 本身仍然只承诺最小读写语义；拓扑、会话等需要自动过期的
// 数据使用 LeaseKV，不支持租约的后端会退回普通 Put。
type Lease interface {
	Put(ctx context.Context, key, value string) error
	KeepAliveOnce(ctx context.Context) error
	Revoke(ctx context.Context) error
}

// LeaseKV 是带租约能力的 KV。
type LeaseKV interface {
	KV
	Grant(ctx context.Context, ttl time.Duration) (Lease, error)
}

// memoryLease 是 MemoryKV 的租约实现：
// KeepAliveOnce 续期，过期后删除挂在该租约上的键，Revoke 立即删除。
type memoryLease struct {
	kv      *MemoryKV
	id      int64
	ttl     time.Duration
	timer   *time.Timer
	keys    map[string]struct{}
	mu      sync.Mutex
	expired bool
	revoked bool
}

func (m *MemoryKV) Grant(_ context.Context, ttl time.Duration) (Lease, error) {
	if ttl <= 0 {
		ttl = time.Second
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextLease++
	l := &memoryLease{
		kv:   m,
		id:   m.nextLease,
		ttl:  ttl,
		keys: make(map[string]struct{}),
	}
	m.leases[l.id] = l
	l.timer = time.AfterFunc(ttl, func() { m.expireLease(l.id) })
	return l, nil
}

func (l *memoryLease) Put(_ context.Context, key, value string) error {
	// 锁顺序必须与 Revoke/expireLease 一致：先 kv.mu，再 lease.mu。
	l.kv.mu.Lock()
	defer l.kv.mu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.expired || l.revoked {
		return ErrLeaseExpired
	}
	l.keys[key] = struct{}{}
	l.kv.leaseOf[key] = l.id
	l.kv.values[key] = value
	l.kv.notifyLocked(key, value)
	if l.timer != nil {
		l.timer.Reset(l.ttl)
	}
	return nil
}

func (l *memoryLease) KeepAliveOnce(context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.expired || l.revoked {
		return ErrLeaseExpired
	}
	if l.timer != nil {
		l.timer.Reset(l.ttl)
	}
	return nil
}

func (l *memoryLease) Revoke(context.Context) error {
	l.kv.mu.Lock()
	defer l.kv.mu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.revoked {
		return nil
	}
	l.revoked = true
	if l.timer != nil {
		l.timer.Stop()
	}
	l.kv.removeLeaseLocked(l)
	return nil
}

func (m *MemoryKV) expireLease(id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[id]
	if !ok || l.revoked {
		return
	}
	l.mu.Lock()
	l.expired = true
	l.mu.Unlock()
	m.removeLeaseLocked(l)
}

func (m *MemoryKV) removeLeaseLocked(l *memoryLease) {
	for key := range l.keys {
		if m.leaseOf[key] != l.id {
			continue
		}
		delete(m.values, key)
		delete(m.leaseOf, key)
		m.notifyLocked(key, "")
	}
	delete(m.leases, l.id)
}

var (
	_ LeaseKV = (*MemoryKV)(nil)
	_ Lease   = (*memoryLease)(nil)
)
