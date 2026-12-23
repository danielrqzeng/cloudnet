// Package controlredis holds the manager's ephemeral control-plane state:
// node presence and directed topology edge measurements. Every presence and
// edge key carries a TTL, so a node that stops syncing (or stops reporting an
// edge) disappears without any explicit cleanup.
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
)

// Prefixes shared with the rest of the control plane.
const (
	// PresencePrefix is followed by the decimal node ID.
	PresencePrefix = "cloudnet:presence:"
	// EdgePrefix is followed by the decimal source and destination node IDs.
	EdgePrefix = "cloudnet:topology:edge:"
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

// Store is the manager's ephemeral node-presence and topology-edge store.
// All operations are safe for concurrent use.
type Store interface {
	Ping(ctx context.Context) error
	// Ready is an alias for Ping used by the manager's readiness probe.
	Ready(ctx context.Context) error
	TouchPresence(ctx context.Context, nodeID uint32, ttl time.Duration) error
	ListPresence(ctx context.Context) (map[uint32]bool, error)
	// ReplaceEdges replaces the complete set of edges reported by nodeID and
	// refreshes the TTL of every edge in the set.
	ReplaceEdges(ctx context.Context, nodeID uint32, edges []Edge, ttl time.Duration) error
	ListEdges(ctx context.Context) ([]Edge, error)
	// ClearNode removes nodeID's presence and every edge it reported.
	ClearNode(ctx context.Context, nodeID uint32) error
}

// RedisStore is the go-redis backed Store.
type RedisStore struct {
	client *redis.Client
	// mu serializes multi-step read/modify/write operations performed by this
	// store instance (ReplaceEdges and ClearNode) so concurrent calls cannot
	// leave a stale edge behind.
	mu sync.Mutex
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

	opts := &redis.Options{
		Addr:     trimmed,
		Password: password,
		DB:       db,
	}
	if useTLS {
		opts.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return &RedisStore{client: redis.NewClient(opts)}, nil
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

type presenceValue struct {
	NodeID  uint32 `json:"node_id"`
	Updated int64  `json:"updated"`
}

// TouchPresence marks nodeID online for ttl, refreshing the previous entry.
func (s *RedisStore) TouchPresence(ctx context.Context, nodeID uint32, ttl time.Duration) error {
	if ttl <= 0 {
		return fmt.Errorf("controlredis: presence ttl must be positive, got %s", ttl)
	}
	raw, err := json.Marshal(presenceValue{NodeID: nodeID, Updated: time.Now().Unix()})
	if err != nil {
		return err
	}
	return s.client.Set(ctx, presenceKey(nodeID), raw, ttl).Err()
}

// ListPresence returns the set of node IDs with a live presence key.
func (s *RedisStore) ListPresence(ctx context.Context) (map[uint32]bool, error) {
	keys, err := s.scanKeys(ctx, PresencePrefix+"*")
	if err != nil {
		return nil, err
	}
	presence := make(map[uint32]bool, len(keys))
	for _, key := range keys {
		id, ok := parsePresenceKey(key)
		if !ok {
			continue
		}
		presence[id] = true
	}
	return presence, nil
}

// ReplaceEdges declares that edges is the complete, current set of directed
// edges reported by nodeID. Edges previously reported by nodeID that are
// absent from edges are deleted; every returned edge gets ttl. Edge.From is
// always forced to nodeID so an edge can never be attributed to a different
// source. Passing a nil or empty slice clears all of the node's edges.
func (s *RedisStore) ReplaceEdges(ctx context.Context, nodeID uint32, edges []Edge, ttl time.Duration) error {
	if len(edges) > 0 && ttl <= 0 {
		return fmt.Errorf("controlredis: edge ttl must be positive, got %s", ttl)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Index the desired set by destination. A repeated destination is
	// collapsed to the last value, matching normal map semantics.
	desired := make(map[uint32]Edge, len(edges))
	for _, edge := range edges {
		edge.From = nodeID
		desired[edge.To] = edge
	}

	wire := make(map[string]Edge, len(desired))
	for to, edge := range desired {
		wire[edgeKey(nodeID, to)] = edge
	}

	existing, err := s.scanKeys(ctx, edgePrefixForNode(nodeID)+"*")
	if err != nil {
		return err
	}

	pipe := s.client.TxPipeline()
	for _, key := range existing {
		if _, keep := wire[key]; !keep {
			pipe.Del(ctx, key)
		}
	}
	for key, edge := range wire {
		raw, err := json.Marshal(edge)
		if err != nil {
			return fmt.Errorf("controlredis: marshal edge %s: %w", key, err)
		}
		pipe.Set(ctx, key, raw, ttl)
	}
	_, err = pipe.Exec(ctx)
	return err
}

// ListEdges returns every decodable topology edge. Values that are not valid
// JSON edges whose endpoints match the key's endpoints are silently skipped.
func (s *RedisStore) ListEdges(ctx context.Context) ([]Edge, error) {
	keys, err := s.scanKeys(ctx, EdgePrefix+"*")
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return []Edge{}, nil
	}

	values, err := s.client.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}

	edges := make([]Edge, 0, len(keys))
	for i, key := range keys {
		from, to, ok := parseEdgeKey(key)
		if !ok {
			continue
		}
		text, ok := values[i].(string)
		if !ok {
			// The key expired between SCAN and MGET.
			continue
		}
		var edge Edge
		if err := json.Unmarshal([]byte(text), &edge); err != nil {
			continue
		}
		if edge.From != from || edge.To != to {
			continue
		}
		edges = append(edges, edge)
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})
	return edges, nil
}

// ClearNode deletes nodeID's presence key and every edge whose source is
// nodeID. It is a no-op for a node with no state.
func (s *RedisStore) ClearNode(ctx context.Context, nodeID uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	keys, err := s.scanKeys(ctx, edgePrefixForNode(nodeID)+"*")
	if err != nil {
		return err
	}
	keys = append(keys, presenceKey(nodeID))
	return s.client.Del(ctx, keys...).Err()
}

// scanKeys walks the whole keyspace matching pattern using SCAN.
func (s *RedisStore) scanKeys(ctx context.Context, pattern string) ([]string, error) {
	var (
		cursor uint64
		keys   []string
	)
	for {
		batch, next, err := s.client.Scan(ctx, cursor, pattern, 256).Result()
		if err != nil {
			return nil, err
		}
		keys = append(keys, batch...)
		cursor = next
		if cursor == 0 {
			return keys, nil
		}
	}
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

func parsePresenceKey(key string) (uint32, bool) {
	if !strings.HasPrefix(key, PresencePrefix) {
		return 0, false
	}
	id, err := strconv.ParseUint(strings.TrimPrefix(key, PresencePrefix), 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(id), true
}

func parseEdgeKey(key string) (uint32, uint32, bool) {
	if !strings.HasPrefix(key, EdgePrefix) {
		return 0, 0, false
	}
	rest := strings.TrimPrefix(key, EdgePrefix)
	fromText, toText, ok := strings.Cut(rest, ":")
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
