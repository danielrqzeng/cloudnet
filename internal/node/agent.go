package node

import (
	"context"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/registry"
)

// Agent 通过 Registry 注册节点并保持其存活。
type Agent struct {
	registry registry.Registry
	reg      model.NodeRegistration
	ttl      time.Duration
}

// NewAgent 创建一个节点注册/保活代理。
func NewAgent(reg registry.Registry, n model.NodeRegistration, ttl time.Duration) *Agent {
	return &Agent{
		registry: reg,
		reg:      n,
		ttl:      ttl,
	}
}

// Run 注册节点并等待租约丢失或 ctx 取消。
func (a *Agent) Run(ctx context.Context) error {
	r, err := a.registry.Register(ctx, a.reg, a.ttl)
	if err != nil {
		return err
	}
	defer r.Close()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.Done():
		return r.Err()
	}
}
