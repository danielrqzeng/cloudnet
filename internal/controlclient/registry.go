package controlclient

import (
	"context"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/registry"
)

// Registry exposes the manager topology cache through the read-oriented
// registry interface used by proxy discovery. Registration happens through
// the node sync request; Register is therefore a no-op keepalive handle.
type Registry struct {
	c *Client
}

func (c *Client) Registry() registry.Registry { return &Registry{c: c} }

type staticRegistration struct {
	done chan struct{}
}

func (r *staticRegistration) Close() error          { return nil }
func (r *staticRegistration) Done() <-chan struct{} { return r.done }
func (r *staticRegistration) Err() error            { return nil }

func (r *Registry) Register(context.Context, model.NodeRegistration, time.Duration) (registry.Registration, error) {
	return &staticRegistration{done: make(chan struct{})}, nil
}

func (r *Registry) Claim(context.Context, model.NodeRegistration, time.Duration) (registry.Registration, error) {
	return &staticRegistration{done: make(chan struct{})}, nil
}

func (r *Registry) PutNode(context.Context, model.NodeRegistration) error { return nil }
func (r *Registry) DeleteNode(context.Context, string) error              { return nil }

func (r *Registry) GetNode(_ context.Context, id string) (model.NodeRegistration, error) {
	for _, n := range r.c.Nodes() {
		if n.ID == id {
			return n, nil
		}
	}
	return model.NodeRegistration{}, registry.ErrNotFound
}

func (r *Registry) ListNodes(_ context.Context, labels map[string]string) ([]model.NodeRegistration, error) {
	all := r.c.Nodes()
	if len(labels) == 0 {
		return all, nil
	}
	out := make([]model.NodeRegistration, 0, len(all))
	for _, n := range all {
		if matchLabels(n.Labels, labels) {
			out = append(out, n)
		}
	}
	return out, nil
}

func matchLabels(have, want map[string]string) bool {
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}

func (r *Registry) WatchNodes(ctx context.Context, labels map[string]string) (<-chan registry.NodeEvent, error) {
	ch := make(chan registry.NodeEvent, 16)
	go func() {
		defer close(ch)
		known := make(map[string]model.NodeRegistration)
		send := func(ev registry.NodeEvent) bool {
			select {
			case ch <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}
		tick := func() bool {
			snap := make(map[string]model.NodeRegistration)
			for _, n := range r.c.Nodes() {
				if len(labels) > 0 && !matchLabels(n.Labels, labels) {
					continue
				}
				snap[n.ID] = n
			}
			for id, n := range snap {
				if old, ok := known[id]; ok && old.Index == n.Index && old.Type == n.Type && old.Inner == n.Inner {
					continue
				}
				if !send(registry.NodeEvent{Type: registry.EventPut, Node: n}) {
					return false
				}
			}
			for id := range known {
				if _, ok := snap[id]; !ok {
					if !send(registry.NodeEvent{Type: registry.EventDelete, Node: model.NodeRegistration{ID: id}}) {
						return false
					}
				}
			}
			known = snap
			return true
		}
		if !tick() {
			return
		}
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !tick() {
					return
				}
			}
		}
	}()
	return ch, nil
}

var _ registry.Registry = (*Registry)(nil)
