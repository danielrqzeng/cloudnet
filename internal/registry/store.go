package registry

import (
	"context"
	"errors"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

var (
	ErrNotFound    = errors.New("node not found")
	ErrNodeClaimed = errors.New("node id is claimed by a different index or type")
)

// EventType 是节点监听事件的类型。
type EventType int

const (
	EventPut EventType = iota + 1
	EventDelete
)

// NodeEvent 是节点注册表的一次变化。删除事件只保证 Node.ID 有效。
type NodeEvent struct {
	Type EventType
	Node model.NodeRegistration
}

// Registration 是一次节点注册的句柄。
//
// Close 主动注销；Done 在租约/心跳丢失或 Close 后关闭；
// Err 返回导致注销的错误。
type Registration interface {
	Close() error
	Done() <-chan struct{}
	Err() error
}

// Registry 是节点注册表。它只暴露 CloudNet 需要的业务语义：
// 注册并保活、CRUD 和监听。etcd 租约、Nacos 心跳等细节由适配器处理。
type Registry interface {
	Register(ctx context.Context, n model.NodeRegistration, ttl time.Duration) (Registration, error)
	// Claim registers a node name for one index/type. Re-claiming the same
	// index/type takes over the record and lease; a different index/type fails
	// with ErrNodeClaimed.
	Claim(ctx context.Context, n model.NodeRegistration, ttl time.Duration) (Registration, error)

	PutNode(ctx context.Context, n model.NodeRegistration) error
	GetNode(ctx context.Context, id string) (model.NodeRegistration, error)
	ListNodes(ctx context.Context, labels map[string]string) ([]model.NodeRegistration, error)
	DeleteNode(ctx context.Context, id string) error

	// WatchNodes 先发送当前匹配的节点快照，再持续发送变化。
	// 调用方不需要自己处理 list+watch 的竞态。
	WatchNodes(ctx context.Context, labels map[string]string) (<-chan NodeEvent, error)
}
