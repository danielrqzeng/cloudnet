package mgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/controlredis"
	"github.com/danielrqzeng/cloudnet/internal/controlstore"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/registry"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// controlKV exposes SQLite/Redis control state through the legacy KV view
// consumed by the manager's existing config/topology/traffic/stat handlers.
// Nodes never use this adapter: they have a local ControlKV on the node side.
type controlKV struct {
	store  *controlstore.Store
	redis  controlredis.Store
	prefix string
}

var _ configstore.KV = (*controlKV)(nil)

func newControlKV(store *controlstore.Store, redis controlredis.Store, prefix string) *controlKV {
	return &controlKV{store: store, redis: redis, prefix: strings.TrimRight(prefix, "/")}
}

func (k *controlKV) configKey(key string) (string, bool) {
	base := k.prefix + "/config/"
	if strings.HasPrefix(key, base) {
		return strings.TrimPrefix(key, base), true
	}
	return "", false
}

func (k *controlKV) Put(ctx context.Context, key, value string) error {
	if name, ok := k.configKey(key); ok {
		_, err := k.store.SetConfig(ctx, name, value)
		return err
	}
	return fmt.Errorf("controlKV: unsupported Put %q", key)
}

func (k *controlKV) Get(ctx context.Context, key string) (string, bool, error) {
	if name, ok := k.configKey(key); ok {
		values, _, err := k.store.Config(ctx)
		if err != nil {
			return "", false, err
		}
		v, ok := values[name]
		return v, ok, nil
	}
	return "", false, nil
}

func (k *controlKV) Delete(ctx context.Context, key string) error {
	if name, ok := k.configKey(key); ok {
		_, err := k.store.DeleteConfig(ctx, name)
		return err
	}
	return fmt.Errorf("controlKV: unsupported Delete %q", key)
}

func (k *controlKV) List(ctx context.Context, prefix string) (map[string]string, error) {
	prefix = strings.TrimRight(prefix, "/")
	switch {
	case strings.HasSuffix(prefix, "/config"):
		values, _, err := k.store.Config(ctx)
		if err != nil {
			return nil, err
		}
		out := make(map[string]string, len(values))
		for key, value := range values {
			out[prefix+"/"+key] = value
		}
		return out, nil
	case strings.HasSuffix(prefix, "/topology/matrix"):
		if k.redis == nil {
			return map[string]string{}, nil
		}
		edges, err := k.redis.ListEdges(ctx)
		if err != nil {
			return nil, err
		}
		out := make(map[string]string, len(edges))
		for _, e := range edges {
			raw, _ := json.Marshal(e)
			out[fmt.Sprintf("%s/%d/%d", prefix, e.From, e.To)] = string(raw)
		}
		return out, nil
	case strings.HasSuffix(prefix, "/traffic"):
		rows, err := k.store.TrafficSince(ctx, 0)
		if err != nil {
			return nil, err
		}
		nodes, err := k.store.Nodes(ctx)
		if err != nil {
			return nil, err
		}
		indexByID := make(map[string]uint32, len(nodes))
		for _, n := range nodes {
			indexByID[n.Registration.ID] = n.Registration.Index
		}
		out := make(map[string]string, len(rows))
		for _, r := range rows {
			idx := indexByID[r.NodeID]
			if idx == 0 {
				continue
			}
			raw, _ := json.Marshal(struct {
				Packets uint64 `json:"packets"`
				Bytes   uint64 `json:"bytes"`
			}{r.Packets, r.Bytes})
			key := fmt.Sprintf("%s/%d/%d/%s/%d/%d", prefix, idx, r.Bucket, r.Direction, r.FromNode, r.ToNode)
			out[key] = string(raw)
		}
		return out, nil
	case strings.HasSuffix(prefix, "/stat"):
		rows, err := k.store.SessionStatsSince(ctx, 0)
		if err != nil {
			return nil, err
		}
		nodes, err := k.store.Nodes(ctx)
		if err != nil {
			return nil, err
		}
		indexByID := make(map[string]uint32, len(nodes))
		for _, n := range nodes {
			indexByID[n.Registration.ID] = n.Registration.Index
		}
		out := make(map[string]string, len(rows))
		for _, r := range rows {
			idx := indexByID[r.NodeID]
			if idx == 0 {
				continue
			}
			var value any
			if r.Type == "session" {
				value = struct {
					Created uint64 `json:"created"`
					Closed  uint64 `json:"closed"`
				}{r.Created, r.Closed}
			} else {
				value = struct {
					Packets uint64 `json:"packets"`
					Bytes   uint64 `json:"bytes"`
				}{r.Packets, r.Bytes}
			}
			raw, _ := json.Marshal(value)
			out[fmt.Sprintf("%s/%d/%d/%s", prefix, r.Bucket, idx, r.Type)] = string(raw)
		}
		return out, nil
	}
	return map[string]string{}, nil
}

// Watch polls the config revision. Dynamic configuration is small and only
// changes on manager writes; a one-second poll is sufficient for the existing
// manager-side config.Store API.
func (k *controlKV) Watch(ctx context.Context, key string) (<-chan string, error) {
	ch := make(chan string, 1)
	go func() {
		defer close(ch)
		var last string
		send := func() {
			v, _, err := k.Get(ctx, key)
			if err != nil {
				return
			}
			if v != last {
				last = v
				select {
				case ch <- v:
				case <-ctx.Done():
				}
			}
		}
		send()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				send()
			}
		}
	}()
	return ch, nil
}

// controlRegistry adapts the SQLite node table to registry.Registry for the
// manager's read/write APIs.
type controlRegistry struct {
	store *controlstore.Store
	redis controlredis.Store
}

var _ registry.Registry = (*controlRegistry)(nil)

type controlRegistration struct{ done chan struct{} }

func (r *controlRegistration) Close() error          { return nil }
func (r *controlRegistration) Done() <-chan struct{} { return r.done }
func (r *controlRegistration) Err() error            { return nil }

func (r *controlRegistry) upsert(ctx context.Context, n model.NodeRegistration, ttl time.Duration) error {
	if err := n.Validate(); err != nil {
		return err
	}
	if r.redis == nil {
		return fmt.Errorf("redis control store not configured")
	}
	if ttl <= 0 {
		ttl = controlNodeTTL
	}
	return r.redis.UpsertNode(ctx, n, ttl)
}

func (r *controlRegistry) Register(ctx context.Context, n model.NodeRegistration, ttl time.Duration) (registry.Registration, error) {
	if err := r.upsert(ctx, n, ttl); err != nil {
		return nil, err
	}
	return &controlRegistration{done: make(chan struct{})}, nil
}

func (r *controlRegistry) Claim(ctx context.Context, n model.NodeRegistration, _ time.Duration) (registry.Registration, error) {
	return r.Register(ctx, n, 0)
}

func (r *controlRegistry) PutNode(ctx context.Context, n model.NodeRegistration) error {
	return r.upsert(ctx, n, controlNodeTTL)
}

func (r *controlRegistry) GetNode(ctx context.Context, id string) (model.NodeRegistration, error) {
	if r.redis == nil {
		return model.NodeRegistration{}, errors.New("redis control store not configured")
	}
	nodes, err := r.redis.ListNodes(ctx)
	if err != nil {
		return model.NodeRegistration{}, err
	}
	for _, n := range nodes {
		if n.ID == id {
			return n, nil
		}
	}
	return model.NodeRegistration{}, registry.ErrNotFound
}

func (r *controlRegistry) ListNodes(ctx context.Context) ([]model.NodeRegistration, error) {
	if r.redis == nil {
		return []model.NodeRegistration{}, nil
	}
	return r.redis.ListNodes(ctx)
}

func (r *controlRegistry) DeleteNode(ctx context.Context, id string) error {
	if r.redis != nil {
		if nodes, err := r.redis.ListNodes(ctx); err == nil {
			for _, n := range nodes {
				if n.ID == id {
					_ = r.redis.ClearNode(ctx, n.Index)
					break
				}
			}
		}
	}
	return r.store.RevokeNode(ctx, id, "")
}

func (r *controlRegistry) WatchNodes(ctx context.Context) (<-chan registry.NodeEvent, error) {
	ch := make(chan registry.NodeEvent, 16)
	go func() {
		defer close(ch)
		var seen map[string]model.NodeRegistration
		refresh := func() {
			nodes, err := r.ListNodes(ctx)
			if err != nil {
				return
			}
			next := make(map[string]model.NodeRegistration, len(nodes))
			for _, n := range nodes {
				next[n.ID] = n
				if _, ok := seen[n.ID]; !ok {
					select {
					case ch <- registry.NodeEvent{Type: registry.EventPut, Node: n}:
					case <-ctx.Done():
						return
					}
				}
			}
			for id, n := range seen {
				if _, ok := next[id]; !ok {
					select {
					case ch <- registry.NodeEvent{Type: registry.EventDelete, Node: n}:
					case <-ctx.Done():
						return
					}
				}
			}
			seen = next
		}
		refresh()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				refresh()
			}
		}
	}()
	return ch, nil
}

// controlRevocations adapts revoked certificate serials in SQLite.
type controlRevocations struct{ store *controlstore.Store }

var _ pki.Revocations = (*controlRevocations)(nil)

func (r *controlRevocations) Revoke(ctx context.Context, serialHex string) error {
	_, err := r.store.RevokeBySerial(ctx, serialHex)
	return err
}

func (r *controlRevocations) List(ctx context.Context) ([]string, error) {
	return r.store.ListRevocations(ctx)
}

// controlJoinTokens keeps the existing signed join-token format while storing
// consumed/issued JTI state in SQLite.
type controlJoinTokens struct {
	store  *controlstore.Store
	secret []byte
}

var _ pki.JoinTokens = (*controlJoinTokens)(nil)

func newControlJoinTokens(store *controlstore.Store, secret []byte) *controlJoinTokens {
	return &controlJoinTokens{store: store, secret: secret}
}

// NewControlKV exposes the SQLite/Redis-backed manager KV view to the app
// wiring. Nodes use their own controlclient KV instead.
func NewControlKV(store *controlstore.Store, redis controlredis.Store, prefix string) configstore.KV {
	return newControlKV(store, redis, prefix)
}

// NewControlRegistry exposes live Redis node registrations as the manager
// registry while using SQLite for durable identity and revocations.
func NewControlRegistry(store *controlstore.Store, redis controlredis.Store) registry.Registry {
	return &controlRegistry{store: store, redis: redis}
}

// NewControlRevocations exposes SQLite revocations to the PKI/CRL handlers.
func NewControlRevocations(store *controlstore.Store) pki.Revocations {
	return &controlRevocations{store: store}
}

// NewControlJoinTokens exposes the SQLite-backed one-time join token store.
func NewControlJoinTokens(store *controlstore.Store, secret []byte) pki.JoinTokens {
	return newControlJoinTokens(store, secret)
}

func (t *controlJoinTokens) Issue(nodeID string, ttl time.Duration) (string, error) {
	token, jti, exp, err := pki.SignJoinToken(t.secret, nodeID, ttl)
	if err != nil {
		return "", err
	}
	if err := t.store.SaveJoinToken(context.Background(), pki.HashJoinJTI(jti), nodeID, exp); err != nil {
		return "", err
	}
	return token, nil
}

func (t *controlJoinTokens) Consume(raw, nodeID string) error {
	claims, err := pki.ParseJoinToken(t.secret, raw, nodeID)
	if err != nil {
		return err
	}
	return t.store.ConsumeJoinToken(context.Background(), pki.HashJoinJTI(claims.ID), nodeID)
}

// HashJoin verifies a join token and returns the JTI hash for atomic
// consumption by controlstore.JoinNodeWithToken.
func (t *controlJoinTokens) HashJoin(raw, nodeID string) (string, error) {
	claims, err := pki.ParseJoinToken(t.secret, raw, nodeID)
	if err != nil {
		return "", err
	}
	return pki.HashJoinJTI(claims.ID), nil
}

// compile-time reference to keep types import aligned for node range helpers.
var _ = types.NodeTypeEmbed
var _ = strconv.Itoa
