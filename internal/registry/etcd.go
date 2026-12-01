package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

// Etcd is the production Store. Keys live under <prefix>/nodes/<id>.
type Etcd struct {
	cli    *clientv3.Client
	prefix string
}

// NewEtcd creates an etcd-backed registry.
func NewEtcd(endpoints []string, prefix string) (*Etcd, error) {
	cli, err := clientv3.New(clientv3.Config{
		Endpoints:   endpoints,
		DialTimeout: 5 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	return &Etcd{cli: cli, prefix: prefix}, nil
}

// NewEtcdClient wraps an existing client. The caller owns the client.
func NewEtcdClient(cli *clientv3.Client, prefix string) *Etcd {
	return &Etcd{cli: cli, prefix: prefix}
}

// Close closes the etcd client.
func (e *Etcd) Close() error { return e.cli.Close() }

func (e *Etcd) key(id string) string { return e.prefix + "/nodes/" + id }

// PutNode upserts a node registration.
func (e *Etcd) PutNode(ctx context.Context, n model.NodeRegistration) error {
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	_, err = e.cli.Put(ctx, e.key(n.ID), string(b))
	return err
}

// GetNode returns a node by id.
func (e *Etcd) GetNode(ctx context.Context, id string) (model.NodeRegistration, error) {
	resp, err := e.cli.Get(ctx, e.key(id))
	if err != nil {
		return model.NodeRegistration{}, err
	}
	if len(resp.Kvs) == 0 {
		return model.NodeRegistration{}, ErrNotFound
	}
	var n model.NodeRegistration
	if err := json.Unmarshal(resp.Kvs[0].Value, &n); err != nil {
		return model.NodeRegistration{}, fmt.Errorf("decode node: %w", err)
	}
	return n, nil
}

// ListNodes returns nodes matching all labels.
func (e *Etcd) ListNodes(ctx context.Context, labels map[string]string) ([]model.NodeRegistration, error) {
	resp, err := e.cli.Get(ctx, e.prefix+"/nodes/", clientv3.WithPrefix())
	if err != nil {
		return nil, err
	}
	out := make([]model.NodeRegistration, 0, len(resp.Kvs))
	for _, kv := range resp.Kvs {
		var n model.NodeRegistration
		if err := json.Unmarshal(kv.Value, &n); err != nil {
			continue
		}
		if n.MatchLabels(labels) {
			out = append(out, n)
		}
	}
	return out, nil
}

// DeleteNode removes a node registration.
func (e *Etcd) DeleteNode(ctx context.Context, id string) error {
	resp, err := e.cli.Delete(ctx, e.key(id))
	if err != nil {
		return err
	}
	if resp.Deleted == 0 {
		return ErrNotFound
	}
	return nil
}
