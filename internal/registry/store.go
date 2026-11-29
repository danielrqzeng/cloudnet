package registry

import (
	"context"
	"errors"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

var ErrNotFound = errors.New("node not found")

// Store is the node registry. The M0 implementation is in-memory; the
// production implementation is etcd.
type Store interface {
	PutNode(ctx context.Context, n model.NodeRegistration) error
	GetNode(ctx context.Context, id string) (model.NodeRegistration, error)
	ListNodes(ctx context.Context, labels map[string]string) ([]model.NodeRegistration, error)
	DeleteNode(ctx context.Context, id string) error
}
