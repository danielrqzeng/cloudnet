package probe

import (
	"sync"
	"time"
)

// Interval is a hot-reloadable probe interval. Wake fires when it changes so
// an in-flight sleep can restart with the new value.
type Interval struct {
	mu   sync.RWMutex
	d    time.Duration
	wake chan struct{}
}

func NewInterval(d time.Duration) *Interval {
	return &Interval{d: d, wake: make(chan struct{})}
}

func (i *Interval) Duration() time.Duration {
	i.mu.RLock()
	defer i.mu.RUnlock()
	if i.d <= 0 {
		return 10 * time.Second
	}
	return i.d
}

func (i *Interval) Raw() time.Duration {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.d
}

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

func (i *Interval) Wake() <-chan struct{} {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.wake
}
