package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

// Etcd 是生产环境使用的 Registry。键位于 <prefix>/nodes/<id> 下。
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
	return &Etcd{
		cli:    cli,
		prefix: prefix,
	}, nil
}

// NewEtcdClient 包装一个已有的客户端。客户端由调用方负责管理。
func NewEtcdClient(cli *clientv3.Client, prefix string) *Etcd {
	return &Etcd{
		cli:    cli,
		prefix: prefix,
	}
}

// Close 关闭 etcd 客户端。
func (e *Etcd) Close() error { return e.cli.Close() }

func (e *Etcd) key(id string) string { return e.prefix + "/nodes/" + id }

// Register 用 etcd 租约注册节点并启动 keepalive。
func (e *Etcd) Register(ctx context.Context, n model.NodeRegistration, ttl time.Duration) (Registration, error) {
	b, err := json.Marshal(n)
	if err != nil {
		return nil, err
	}
	seconds := int64(ttl.Seconds())
	if seconds <= 0 {
		seconds = 30
	}
	lease, err := e.cli.Grant(ctx, seconds)
	if err != nil {
		return nil, err
	}
	if _, err := e.cli.Put(ctx, e.key(n.ID), string(b), clientv3.WithLease(lease.ID)); err != nil {
		_, _ = e.cli.Revoke(context.Background(), lease.ID)
		return nil, err
	}
	ch, err := e.cli.KeepAlive(ctx, lease.ID)
	if err != nil {
		_, _ = e.cli.Revoke(context.Background(), lease.ID)
		return nil, err
	}
	r := &etcdRegistration{
		cli:     e.cli,
		leaseID: lease.ID,
		done:    make(chan struct{}),
	}
	go r.keepAlive(ctx, ch)
	return r, nil
}

// Claim 原子地按节点 ID 注册，同名同 Index/Type 可接管，冲突返回 ErrNodeClaimed。
func (e *Etcd) Claim(ctx context.Context, n model.NodeRegistration, ttl time.Duration) (Registration, error) {
	b, err := json.Marshal(n)
	if err != nil {
		return nil, err
	}
	seconds := int64(ttl.Seconds())
	if seconds <= 0 {
		seconds = 30
	}
	key := e.key(n.ID)
	for attempt := 0; attempt < 8; attempt++ {
		get, err := e.cli.Get(ctx, key)
		if err != nil {
			return nil, err
		}
		var modRevision int64
		if len(get.Kvs) > 0 {
			existing, ok := decodeNode(get.Kvs[0].Value)
			if !ok || existing.Index != n.Index || existing.Type != n.Type {
				return nil, ErrNodeClaimed
			}
			modRevision = get.Kvs[0].ModRevision
		}
		lease, err := e.cli.Grant(ctx, seconds)
		if err != nil {
			return nil, err
		}
		var txn clientv3.Txn
		if modRevision > 0 {
			txn = e.cli.Txn(ctx).If(clientv3.Compare(clientv3.ModRevision(key), "=", modRevision))
		} else {
			txn = e.cli.Txn(ctx).If(clientv3.Compare(clientv3.CreateRevision(key), "=", 0))
		}
		resp, err := txn.Then(clientv3.OpPut(key, string(b), clientv3.WithLease(lease.ID))).Commit()
		if err != nil {
			_, _ = e.cli.Revoke(context.Background(), lease.ID)
			return nil, err
		}
		if !resp.Succeeded {
			_, _ = e.cli.Revoke(context.Background(), lease.ID)
			continue
		}
		ch, err := e.cli.KeepAlive(ctx, lease.ID)
		if err != nil {
			_, _ = e.cli.Revoke(context.Background(), lease.ID)
			return nil, err
		}
		r := &etcdRegistration{
			cli:     e.cli,
			leaseID: lease.ID,
			done:    make(chan struct{}),
		}
		go r.keepAlive(ctx, ch)
		return r, nil
	}
	return nil, fmt.Errorf("claim %s: too many concurrent updates", n.ID)
}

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

// WatchNodes 先发送当前快照，再从快照 revision 之后 watch。
func (e *Etcd) WatchNodes(ctx context.Context, labels map[string]string) (<-chan NodeEvent, error) {
	resp, err := e.cli.Get(ctx, e.prefix+"/nodes/", clientv3.WithPrefix())
	if err != nil {
		return nil, err
	}
	ch := make(chan NodeEvent, 64)
	rev := resp.Header.Revision
	go func() {
		defer close(ch)
		for _, kv := range resp.Kvs {
			if n, ok := decodeNode(kv.Value); ok && n.MatchLabels(labels) {
				if !sendEvent(ctx, ch, NodeEvent{Type: EventPut, Node: n}) {
					return
				}
			}
		}
		wch := e.cli.Watch(ctx, e.prefix+"/nodes/", clientv3.WithPrefix(), clientv3.WithRev(rev+1))
		for wresp := range wch {
			for _, ev := range wresp.Events {
				event := nodeEvent(ev)
				if event.Node.ID == "" {
					continue
				}
				if event.Type == EventPut && !event.Node.MatchLabels(labels) {
					continue
				}
				if !sendEvent(ctx, ch, event) {
					return
				}
			}
		}
	}()
	return ch, nil
}

func nodeEvent(ev *clientv3.Event) NodeEvent {
	id := keyID(string(ev.Kv.Key))
	if ev.Type == clientv3.EventTypeDelete {
		return NodeEvent{Type: EventDelete, Node: model.NodeRegistration{ID: id}}
	}
	n, ok := decodeNode(ev.Kv.Value)
	if !ok {
		return NodeEvent{}
	}
	return NodeEvent{Type: EventPut, Node: n}
}

func decodeNode(b []byte) (model.NodeRegistration, bool) {
	var n model.NodeRegistration
	if err := json.Unmarshal(b, &n); err != nil {
		return model.NodeRegistration{}, false
	}
	return n, true
}

func keyID(key string) string {
	if i := strings.LastIndex(key, "/"); i >= 0 {
		return key[i+1:]
	}
	return key
}

func sendEvent(ctx context.Context, ch chan<- NodeEvent, ev NodeEvent) bool {
	select {
	case ch <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

type etcdRegistration struct {
	cli     *clientv3.Client
	leaseID clientv3.LeaseID
	once    sync.Once
	done    chan struct{}
	mu      sync.RWMutex
	err     error
}

func (r *etcdRegistration) Close() error {
	_, _ = r.cli.Revoke(context.Background(), r.leaseID)
	r.finish(nil)
	return nil
}

func (r *etcdRegistration) Done() <-chan struct{} { return r.done }

func (r *etcdRegistration) Err() error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.err
}

func (r *etcdRegistration) keepAlive(ctx context.Context, ch <-chan *clientv3.LeaseKeepAliveResponse) {
	for {
		select {
		case <-ctx.Done():
			r.finish(ctx.Err())
			return
		case <-r.done:
			return
		case _, ok := <-ch:
			if !ok {
				r.finish(fmt.Errorf("etcd lease keepalive closed"))
				return
			}
		}
	}
}

func (r *etcdRegistration) finish(err error) {
	r.once.Do(func() {
		r.mu.Lock()
		r.err = err
		r.mu.Unlock()
		close(r.done)
	})
}

var _ Registry = (*Etcd)(nil)
