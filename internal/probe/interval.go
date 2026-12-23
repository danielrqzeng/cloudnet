package probe

import (
	"sync"
	"time"
)

// DefaultInterval is the default topology probe interval when a node
// does not configure probe_interval_second.
const DefaultInterval = 30 * time.Second

// Interval 是一个可热更新的探测间隔。当它变化时 Wake 会触发，
// 以便正在进行的等待能用新值重新开始。
type Interval struct {
	mu   sync.RWMutex
	d    time.Duration
	wake chan struct{}
}

// NewInterval 创建一个可热更新的间隔。
func NewInterval(d time.Duration) *Interval {
	return &Interval{
		d:    d,
		wake: make(chan struct{}),
	}
}

// Duration 返回当前间隔。
func (i *Interval) Duration() time.Duration {
	i.mu.RLock()
	defer i.mu.RUnlock()
	if i.d <= 0 {
		return DefaultInterval
	}
	return i.d
}

// Raw 返回当前间隔，不应用默认值。
func (i *Interval) Raw() time.Duration {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.d
}

// Set 更新间隔并唤醒等待者。
func (i *Interval) Set(d time.Duration) {
	if d <= 0 {
		return
	}
	i.mu.Lock()
	if i.d == d {
		i.mu.Unlock()
		return
	}
	i.d = d
	close(i.wake)
	i.wake = make(chan struct{})
	i.mu.Unlock()
}

// Wake 返回一个在间隔变化时关闭的通道。
func (i *Interval) Wake() <-chan struct{} {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.wake
}
