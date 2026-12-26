// Package controlredis holds the manager's ephemeral control-plane state:
// live node registrations and directed topology edge measurements. Node
// registrations are indexed with a sorted set (expiry score) and stored as
// expiring JSON values; edges use the same pattern. No SCAN is used.
package controlredis

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

// Prefixes shared with the rest of the control plane.
const (
	// PresencePrefix is followed by the decimal node ID (legacy presence key).
	PresencePrefix = "cloudnet:presence:"
	// EdgePrefix is followed by the decimal source and destination node IDs.
	EdgePrefix = "cloudnet:topology:edge:"

	NodeIndexKey  = "cloudnet:nodes"
	nodeKeyPrefix = "cloudnet:node:"
	edgeIndexKey  = "cloudnet:topology:edges"
	edgeSetPrefix = "cloudnet:topology:edge-set:"
)

// Edge is one directed link measurement reported by its source node. Its JSON
// shape matches controlproto.Edge.
type Edge struct {
	From    uint32  `json:"from"`
	To      uint32  `json:"to"`
	RTTms   float64 `json:"rtt_ms"`
	Loss    float64 `json:"loss"`
	Jitter  float64 `json:"jitter"`
	Cost    float64 `json:"cost"`
	Updated int64   `json:"updated"`
}

// Store is the manager's ephemeral live-node and topology-edge store.
// All operations are safe for concurrent use.
type Store interface {
	Ping(ctx context.Context) error
	// Ready is an alias for Ping used by the manager's readiness probe.
	Ready(ctx context.Context) error

	// UpsertNode stores a live node registration and refreshes its expiry.
	UpsertNode(ctx context.Context, reg model.NodeRegistration, ttl time.Duration) error
	ListNodes(ctx context.Context) ([]model.NodeRegistration, error)
	ListNode(ctx context.Context, nodeID uint32) (model.NodeRegistration, bool, error)
	TouchPresence(ctx context.Context, nodeID uint32, ttl time.Duration) error
	ListPresence(ctx context.Context) (map[uint32]bool, error)

	// ReplaceEdges replaces the complete set of edges reported by nodeID and
	// refreshes the TTL of every edge in the set.
	ReplaceEdges(ctx context.Context, nodeID uint32, edges []Edge, ttl time.Duration) error
	ListEdges(ctx context.Context) ([]Edge, error)
	// ClearNode removes nodeID's live registration and every edge it reported.
	ClearNode(ctx context.Context, nodeID uint32) error
}

// RedisStore is the go-redis backed Store.
type RedisStore struct {
	client *redis.Client
	mu     sync.Mutex
	now    func() time.Time
}

var _ Store = (*RedisStore)(nil)

// New returns a Redis-backed store. The address may be a comma-separated
// list; the first non-empty entry is used. Redis connectivity is not checked
// here (the manager starts even while Redis is down and reports readiness via
// Ready).
func New(addr, password string, db int, useTLS bool) (*RedisStore, error) {
	trimmed := ""
	for _, part := range strings.Split(addr, ",") {
		if candidate := strings.TrimSpace(part); candidate != "" {
			trimmed = candidate
			break
		}
	}
	if trimmed == "" {
		return nil, errors.New("controlredis: redis address is required")
	}

	opts := &redis.Options{Addr: trimmed, Password: password, DB: db}
	if useTLS {
		opts.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return &RedisStore{client: redis.NewClient(opts), now: time.Now}, nil
}

// SetNow overrides the clock used for sorted-set expiry scores. It is intended
// for tests; the default is time.Now.
func (s *RedisStore) SetNow(fn func() time.Time) {
	if fn == nil {
		fn = time.Now
	}
	s.now = fn
}

// Close releases the Redis connection pool.
func (s *RedisStore) Close() error {
	if s == nil || s.client == nil {
		return nil
	}
	return s.client.Close()
}

// Ping checks that Redis is reachable.
func (s *RedisStore) Ping(ctx context.Context) error {
	if s == nil || s.client == nil {
		return errors.New("controlredis: store is not initialized")
	}
	return s.client.Ping(ctx).Err()
}

// Ready is the readiness check; it is equivalent to Ping.
func (s *RedisStore) Ready(ctx context.Context) error {
	return s.Ping(ctx)
}

func (s *RedisStore) expiryScore(ttl time.Duration) float64 {
	return float64(s.now().Add(ttl).UnixMilli())
}

// UpsertNode stores a live node registration with ttl and indexes it in the
// sorted-set directory. The node JSON itself carries the TTL, so expired
// members are harmless and are removed lazily during listing.
func (s *RedisStore) UpsertNode(ctx context.Context, reg model.NodeRegistration, ttl time.Duration) error {
	if ttl <= 0 {
		return fmt.Errorf("controlredis: node ttl must be positive, got %s", ttl)
	}
	if reg.Index == 0 {
		return errors.New("controlredis: node index is required")
	}
	raw, err := json.Marshal(reg)
	if err != nil {
		return err
	}
	pipe := s.client.TxPipeline()
	pipe.Set(ctx, nodeKey(reg.Index), raw, ttl)
	pipe.ZAdd(ctx, NodeIndexKey, redis.Z{Score: s.expiryScore(ttl), Member: strconv.FormatUint(uint64(reg.Index), 10)})
	_, err = pipe.Exec(ctx)
	return err
}

// TouchPresence refreshes a live node registration. If no registration was
// stored yet, it records a minimal presence entry; later UpsertNode calls
// replace it with the full registration.
func (s *RedisStore) TouchPresence(ctx context.Context, nodeID uint32, ttl time.Duration) error {
	if ttl <= 0 {
		return fmt.Errorf("controlredis: presence ttl must be positive, got %s", ttl)
	}
	reg, ok, err := s.ListNode(ctx, nodeID)
	if err != nil {
		return err
	}
	if !ok {
		reg = model.NodeRegistration{Index: nodeID}
	}
	if err := s.UpsertNode(ctx, reg, ttl); err != nil {
		return err
	}
	raw, err := json.Marshal(struct {
		NodeID  uint32 `json:"node_id"`
		Updated int64  `json:"updated"`
	}{NodeID: nodeID, Updated: s.now().Unix()})
	if err != nil {
		return err
	}
	return s.client.Set(ctx, presenceKey(nodeID), raw, ttl).Err()
}

// ListNode returns one live node registration.
func (s *RedisStore) ListNode(ctx context.Context, nodeID uint32) (model.NodeRegistration, bool, error) {
	member := strconv.FormatUint(uint64(nodeID), 10)
	raw, err := s.client.Get(ctx, nodeKey(nodeID)).Result()
	if errors.Is(err, redis.Nil) {
		_ = s.client.ZRem(ctx, NodeIndexKey, member).Err()
		return model.NodeRegistration{}, false, nil
	}
	if err != nil {
		return model.NodeRegistration{}, false, err
	}
	var reg model.NodeRegistration
	if err := json.Unmarshal([]byte(raw), &reg); err != nil {
		return model.NodeRegistration{}, false, nil
	}
	return reg, true, nil
}

// ListNodes returns every live node registration from the sorted-set index.
// Stale members whose JSON key expired are removed without scanning the
// keyspace.
func (s *RedisStore) ListNodes(ctx context.Context) ([]model.NodeRegistration, error) {
	items, err := s.client.ZRangeByScoreWithScores(ctx, NodeIndexKey, &redis.ZRangeBy{Min: "-inf", Max: "+inf"}).Result()
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return []model.NodeRegistration{}, nil
	}
	nowMs := float64(s.now().UnixMilli())
	members := make([]string, 0, len(items))
	keys := make([]string, 0, len(items))
	for _, item := range items {
		member, ok := item.Member.(string)
		if !ok {
			continue
		}
		id, err := strconv.ParseUint(member, 10, 32)
		if err != nil {
			continue
		}
		if item.Score <= nowMs {
			_ = s.client.ZRem(ctx, NodeIndexKey, member).Err()
			continue
		}
		members = append(members, member)
		keys = append(keys, nodeKey(uint32(id)))
	}
	if len(keys) == 0 {
		return []model.NodeRegistration{}, nil
	}
	values, err := s.client.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}
	out := make([]model.NodeRegistration, 0, len(values))
	stale := make([]any, 0)
	for i, value := range values {
		text, ok := value.(string)
		if !ok {
			stale = append(stale, members[i])
			continue
		}
		var reg model.NodeRegistration
		if err := json.Unmarshal([]byte(text), &reg); err != nil {
			stale = append(stale, members[i])
			continue
		}
		out = append(out, reg)
	}
	if len(stale) > 0 {
		_ = s.client.ZRem(ctx, NodeIndexKey, stale...).Err()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out, nil
}

// ListPresence returns the set of live node IDs.
func (s *RedisStore) ListPresence(ctx context.Context) (map[uint32]bool, error) {
	nodes, err := s.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	presence := make(map[uint32]bool, len(nodes))
	for _, n := range nodes {
		presence[n.Index] = true
	}
	return presence, nil
}

// ReplaceEdges declares that edges is the complete, current set of directed
// edges reported by nodeID. Edge.From is always forced to nodeID. Passing a
// nil or empty slice clears all of the node's edges.
func (s *RedisStore) ReplaceEdges(ctx context.Context, nodeID uint32, edges []Edge, ttl time.Duration) error {
	if len(edges) > 0 && ttl <= 0 {
		return fmt.Errorf("controlredis: edge ttl must be positive, got %s", ttl)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	desired := make(map[uint32]Edge, len(edges))
	for _, edge := range edges {
		edge.From = nodeID
		desired[edge.To] = edge
	}

	oldMembers, err := s.client.SMembers(ctx, edgeSetKey(nodeID)).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return err
	}
	oldSet := make(map[uint32]bool, len(oldMembers))
	for _, member := range oldMembers {
		to, err := strconv.ParseUint(member, 10, 32)
		if err == nil {
			oldSet[uint32(to)] = true
		}
	}

	pipe := s.client.TxPipeline()
	removed := make([]any, 0)
	for to := range oldSet {
		if _, keep := desired[to]; !keep {
			pipe.Del(ctx, edgeKey(nodeID, to))
			removed = append(removed, fmt.Sprintf("%d:%d", nodeID, to))
		}
	}
	if len(removed) > 0 {
		pipe.ZRem(ctx, edgeIndexKey, removed...)
	}
	pipe.Del(ctx, edgeSetKey(nodeID))
	if len(desired) > 0 {
		newMembers := make([]any, 0, len(desired))
		for to, edge := range desired {
			raw, err := json.Marshal(edge)
			if err != nil {
				return fmt.Errorf("controlredis: marshal edge %d->%d: %w", nodeID, to, err)
			}
			key := edgeKey(nodeID, to)
			pipe.Set(ctx, key, raw, ttl)
			pipe.ZAdd(ctx, edgeIndexKey, redis.Z{Score: s.expiryScore(ttl), Member: fmt.Sprintf("%d:%d", nodeID, to)})
			newMembers = append(newMembers, strconv.FormatUint(uint64(to), 10))
		}
		pipe.SAdd(ctx, edgeSetKey(nodeID), newMembers...)
		pipe.PExpire(ctx, edgeSetKey(nodeID), ttl)
	}
	_, err = pipe.Exec(ctx)
	return err
}

// ListEdges returns every live decodable topology edge via the sorted-set
// index instead of scanning the keyspace.
func (s *RedisStore) ListEdges(ctx context.Context) ([]Edge, error) {
	items, err := s.client.ZRangeByScoreWithScores(ctx, edgeIndexKey, &redis.ZRangeBy{Min: "-inf", Max: "+inf"}).Result()
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return []Edge{}, nil
	}
	nowMs := float64(s.now().UnixMilli())
	members := make([]string, 0, len(items))
	keys := make([]string, 0, len(items))
	for _, item := range items {
		member, ok := item.Member.(string)
		if !ok {
			continue
		}
		if item.Score <= nowMs {
			_ = s.client.ZRem(ctx, edgeIndexKey, member).Err()
			continue
		}
		from, to, ok := parseEdgeMember(member)
		if !ok {
			continue
		}
		members = append(members, member)
		keys = append(keys, edgeKey(from, to))
	}
	if len(keys) == 0 {
		return []Edge{}, nil
	}
	values, err := s.client.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}
	edges := make([]Edge, 0, len(values))
	stale := make([]any, 0)
	for i, value := range values {
		text, ok := value.(string)
		if !ok {
			stale = append(stale, members[i])
			continue
		}
		from, to, _ := parseEdgeMember(members[i])
		var edge Edge
		if err := json.Unmarshal([]byte(text), &edge); err != nil || edge.From != from || edge.To != to {
			stale = append(stale, members[i])
			continue
		}
		edges = append(edges, edge)
	}
	if len(stale) > 0 {
		_ = s.client.ZRem(ctx, edgeIndexKey, stale...).Err()
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})
	return edges, nil
}

// ClearNode removes nodeID's live registration and every edge it reported.
func (s *RedisStore) ClearNode(ctx context.Context, nodeID uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	members, err := s.client.SMembers(ctx, edgeSetKey(nodeID)).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return err
	}
	pipe := s.client.TxPipeline()
	indexMembers := make([]any, 0, len(members))
	for _, member := range members {
		to, err := strconv.ParseUint(member, 10, 32)
		if err != nil {
			continue
		}
		pipe.Del(ctx, edgeKey(nodeID, uint32(to)))
		indexMembers = append(indexMembers, fmt.Sprintf("%d:%d", nodeID, uint32(to)))
	}
	if len(indexMembers) > 0 {
		pipe.ZRem(ctx, edgeIndexKey, indexMembers...)
	}
	pipe.Del(ctx, edgeSetKey(nodeID), nodeKey(nodeID), presenceKey(nodeID))
	pipe.ZRem(ctx, NodeIndexKey, strconv.FormatUint(uint64(nodeID), 10))
	_, err = pipe.Exec(ctx)
	return err
}

func nodeKey(nodeID uint32) string {
	return nodeKeyPrefix + strconv.FormatUint(uint64(nodeID), 10)
}

func presenceKey(nodeID uint32) string {
	return PresencePrefix + strconv.FormatUint(uint64(nodeID), 10)
}

func edgePrefixForNode(nodeID uint32) string {
	return EdgePrefix + strconv.FormatUint(uint64(nodeID), 10) + ":"
}

func edgeKey(from, to uint32) string {
	return edgePrefixForNode(from) + strconv.FormatUint(uint64(to), 10)
}

func edgeSetKey(from uint32) string {
	return edgeSetPrefix + strconv.FormatUint(uint64(from), 10)
}

func parseEdgeMember(member string) (uint32, uint32, bool) {
	fromText, toText, ok := strings.Cut(member, ":")
	if !ok || strings.Contains(toText, ":") {
		return 0, 0, false
	}
	from, err := strconv.ParseUint(fromText, 10, 32)
	if err != nil {
		return 0, 0, false
	}
	to, err := strconv.ParseUint(toText, 10, 32)
	if err != nil {
		return 0, 0, false
	}
	return uint32(from), uint32(to), true
}
