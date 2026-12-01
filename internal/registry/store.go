package registry

import (
	"context"
	"errors"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

var ErrNotFound = errors.New("node not found")

// Store 是节点注册表。M0 实现基于内存；
// 生产实现基于 etcd。
type Store interface {
	PutNode(ctx context.Context, n model.NodeRegistration) error
	GetNode(ctx context.Context, id string) (model.NodeRegistration, error)
	ListNodes(ctx context.Context, labels map[string]string) ([]model.NodeRegistration, error)
	DeleteNode(ctx context.Context, id string) error
}
