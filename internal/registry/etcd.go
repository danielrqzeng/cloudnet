package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

// Etcd 是生产环境使用的 Store。键位于 <prefix>/nodes/<id> 下。
type Etcd struct {
	cli    *clientv3.Client
	prefix string
}

// NewEtcd 创建一个基于 etcd 的注册表。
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

// NewEtcdClient 包装一个已有的客户端。客户端由调用方负责管理。
func NewEtcdClient(cli *clientv3.Client, prefix string) *Etcd {
	return &Etcd{cli: cli, prefix: prefix}
}

// Close 关闭 etcd 客户端。
func (e *Etcd) Close() error { return e.cli.Close() }

func (e *Etcd) key(id string) string { return e.prefix + "/nodes/" + id }

// PutNode 插入或更新节点注册信息。
func (e *Etcd) PutNode(ctx context.Context, n model.NodeRegistration) error {
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	_, err = e.cli.Put(ctx, e.key(n.ID), string(b))
	return err
}

// GetNode 按 id 返回节点。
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

// ListNodes 返回匹配所有标签的节点。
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

// DeleteNode 删除节点注册信息。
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
