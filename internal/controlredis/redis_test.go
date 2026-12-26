package controlredis

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTestStore(t *testing.T) (*RedisStore, *miniredis.Miniredis) {
	t.Helper()
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis.Run: %v", err)
	}
	t.Cleanup(mr.Close)
	store, err := New(mr.Addr(), "", 0, false)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, mr
}

func TestNewValidatesAddress(t *testing.T) {
	for _, addr := range []string{"", "   ", " , , "} {
		if _, err := New(addr, "", 0, false); err == nil {
			t.Fatalf("New(%q) returned nil error for an empty address", addr)
		}
	}

	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis.Run: %v", err)
	}
	t.Cleanup(mr.Close)

	// A comma-separated list uses the first non-empty address.
	store, err := New("  , "+mr.Addr()+" , 127.0.0.1:1", "", 0, false)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Ping(context.Background()); err != nil {
		t.Fatalf("Ping with first comma-separated address: %v", err)
	}
}

func TestPingReadyAndConnectionFailure(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()

	if err := store.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if err := store.Ready(ctx); err != nil {
		t.Fatalf("Ready: %v", err)
	}

	mr.Close()
	if err := store.Ping(ctx); err == nil {
		t.Fatal("Ping succeeded after the Redis server was stopped")
	}
	if err := store.Ready(ctx); err == nil {
		t.Fatal("Ready succeeded after the Redis server was stopped")
	}
}

func TestClose(t *testing.T) {
	store, _ := newTestStore(t)
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := store.Ping(context.Background()); err == nil {
		t.Fatal("Ping succeeded after Close")
	}
}

func TestTouchPresenceAndListPresence(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()

	if got, err := store.ListPresence(ctx); err != nil || len(got) != 0 {
		t.Fatalf("ListPresence on empty store = %v, %v", got, err)
	}

	// Non-numeric presence keys are ignored.
	if err := mr.Set(PresencePrefix+"bogus", "x"); err != nil {
		t.Fatalf("miniredis.Set: %v", err)
	}

	before := time.Now().Unix()
	if err := store.TouchPresence(ctx, 300, 45*time.Second); err != nil {
		t.Fatalf("TouchPresence(300): %v", err)
	}
	if err := store.TouchPresence(ctx, 301, 45*time.Second); err != nil {
		t.Fatalf("TouchPresence(301): %v", err)
	}
	after := time.Now().Unix()

	raw, err := mr.Get(presenceKey(300))
	if err != nil {
		t.Fatalf("presence value missing: %v", err)
	}
	var payload struct {
		NodeID  uint32 `json:"node_id"`
		Updated int64  `json:"updated"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("presence value is not JSON: %v (%q)", err, raw)
	}
	if payload.NodeID != 300 {
		t.Fatalf("presence node_id = %d, want 300", payload.NodeID)
	}
	if payload.Updated < before || payload.Updated > after {
		t.Fatalf("presence updated = %d, want within [%d, %d]", payload.Updated, before, after)
	}
	if ttl := mr.TTL(presenceKey(300)); ttl <= 0 || ttl > 45*time.Second {
		t.Fatalf("presence TTL = %s, want (0, 45s]", ttl)
	}

	got, err := store.ListPresence(ctx)
	if err != nil {
		t.Fatalf("ListPresence: %v", err)
	}
	if len(got) != 2 || !got[300] || !got[301] {
		t.Fatalf("ListPresence = %v, want nodes 300 and 301", got)
	}

	mr.FastForward(46 * time.Second)
	got, err = store.ListPresence(ctx)
	if err != nil {
		t.Fatalf("ListPresence after expiry: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ListPresence after expiry = %v, want empty", got)
	}
	if mr.Exists(presenceKey(300)) || mr.Exists(presenceKey(301)) {
		t.Fatal("presence keys still exist after TTL expiry")
	}
}

func TestTouchPresenceRefreshesTTL(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()

	if err := store.TouchPresence(ctx, 7, 10*time.Second); err != nil {
		t.Fatalf("TouchPresence: %v", err)
	}
	mr.FastForward(6 * time.Second)
	if err := store.TouchPresence(ctx, 7, 10*time.Second); err != nil {
		t.Fatalf("TouchPresence refresh: %v", err)
	}
	mr.FastForward(6 * time.Second) // 12s after the first touch, 6s after the refresh

	got, err := store.ListPresence(ctx)
	if err != nil {
		t.Fatalf("ListPresence: %v", err)
	}
	if !got[7] {
		t.Fatal("presence disappeared before the refreshed TTL elapsed")
	}

	mr.FastForward(5 * time.Second) // 11s after the refresh
	got, err = store.ListPresence(ctx)
	if err != nil {
		t.Fatalf("ListPresence: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ListPresence after refreshed TTL expiry = %v, want empty", got)
	}
}

func TestTouchPresenceRejectsNonPositiveTTL(t *testing.T) {
	store, _ := newTestStore(t)
	for _, ttl := range []time.Duration{0, -time.Second} {
		if err := store.TouchPresence(context.Background(), 1, ttl); err == nil {
			t.Fatalf("TouchPresence with ttl %s returned nil error", ttl)
		}
	}
}

func TestReplaceEdgesAndListEdges(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()

	if got, err := store.ListEdges(ctx); err != nil || len(got) != 0 {
		t.Fatalf("ListEdges on empty store = %v, %v", got, err)
	}

	a := Edge{From: 100, To: 200, RTTms: 1.25, Loss: 0.5, Jitter: 0.125, Cost: 3, Updated: 1760000000}
	b := Edge{From: 100, To: 300, RTTms: 2, Loss: 0, Jitter: 0, Cost: 0, Updated: 1760000001}
	c := Edge{From: 200, To: 100, RTTms: 0.75, Updated: 1760000002}

	if err := store.ReplaceEdges(ctx, 100, []Edge{a, b}, 30*time.Second); err != nil {
		t.Fatalf("ReplaceEdges(100): %v", err)
	}
	if err := store.ReplaceEdges(ctx, 200, []Edge{c}, 30*time.Second); err != nil {
		t.Fatalf("ReplaceEdges(200): %v", err)
	}

	got, err := store.ListEdges(ctx)
	if err != nil {
		t.Fatalf("ListEdges: %v", err)
	}
	want := []Edge{a, b, c}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListEdges = %+v, want %+v", got, want)
	}

	// The stored value is a JSON object whose fields match controlproto.Edge.
	raw, err := mr.Get(edgeKey(100, 200))
	if err != nil {
		t.Fatalf("edge key missing: %v", err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &object); err != nil {
		t.Fatalf("edge value is not a JSON object: %v (%q)", err, raw)
	}
	wantFields := []string{"from", "to", "rtt_ms", "loss", "jitter", "cost", "updated"}
	if len(object) != len(wantFields) {
		t.Fatalf("edge JSON fields = %v, want exactly %v", object, wantFields)
	}
	for _, field := range wantFields {
		if _, ok := object[field]; !ok {
			t.Fatalf("edge JSON is missing field %q: %s", field, raw)
		}
	}

	for _, key := range []string{edgeKey(100, 200), edgeKey(100, 300), edgeKey(200, 100)} {
		if ttl := mr.TTL(key); ttl <= 0 || ttl > 30*time.Second {
			t.Fatalf("TTL(%s) = %s, want (0, 30s]", key, ttl)
		}
	}
}

func TestEdgesExpireAfterTTL(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()

	if err := store.TouchPresence(ctx, 1, 15*time.Second); err != nil {
		t.Fatalf("TouchPresence: %v", err)
	}
	if err := store.ReplaceEdges(ctx, 1, []Edge{{From: 1, To: 2, RTTms: 1}}, 15*time.Second); err != nil {
		t.Fatalf("ReplaceEdges: %v", err)
	}

	mr.FastForward(14 * time.Second)
	if got, err := store.ListEdges(ctx); err != nil || len(got) != 1 {
		t.Fatalf("ListEdges before expiry = %v, %v", got, err)
	}
	if got, err := store.ListPresence(ctx); err != nil || len(got) != 1 {
		t.Fatalf("ListPresence before expiry = %v, %v", got, err)
	}

	mr.FastForward(2 * time.Second)
	if got, err := store.ListEdges(ctx); err != nil || len(got) != 0 {
		t.Fatalf("ListEdges after expiry = %v, %v", got, err)
	}
	if got, err := store.ListPresence(ctx); err != nil || len(got) != 0 {
		t.Fatalf("ListPresence after expiry = %v, %v", got, err)
	}
}

func TestReplaceEdgesRemovesDisappearedEdges(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()

	if err := store.ReplaceEdges(ctx, 100, []Edge{
		{From: 100, To: 1, RTTms: 5},
		{From: 100, To: 2, RTTms: 6},
	}, 60*time.Second); err != nil {
		t.Fatalf("ReplaceEdges initial: %v", err)
	}
	if err := store.ReplaceEdges(ctx, 200, []Edge{
		{From: 200, To: 1, RTTms: 7},
	}, 60*time.Second); err != nil {
		t.Fatalf("ReplaceEdges other node: %v", err)
	}

	// Node 100 now reports only 2 and 3. Edge 2 also carries a foreign From;
	// the store must attribute it to node 100 regardless.
	if err := store.ReplaceEdges(ctx, 100, []Edge{
		{From: 999, To: 2, RTTms: 9, Updated: 42},
		{From: 100, To: 3, RTTms: 8},
	}, 60*time.Second); err != nil {
		t.Fatalf("ReplaceEdges replacement: %v", err)
	}

	if mr.Exists(edgeKey(100, 1)) {
		t.Fatal("disappeared edge cloudnet:topology:edge:100:1 still exists")
	}
	if !mr.Exists(edgeKey(100, 2)) || !mr.Exists(edgeKey(100, 3)) {
		t.Fatal("reported edges are missing after replacement")
	}
	if !mr.Exists(edgeKey(200, 1)) {
		t.Fatal("another node's edge was removed by ReplaceEdges")
	}

	got, err := store.ListEdges(ctx)
	if err != nil {
		t.Fatalf("ListEdges: %v", err)
	}
	want := []Edge{
		{From: 100, To: 2, RTTms: 9, Updated: 42},
		{From: 100, To: 3, RTTms: 8},
		{From: 200, To: 1, RTTms: 7},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListEdges = %+v, want %+v", got, want)
	}

	// A nil slice removes every edge reported by node 100.
	if err := store.ReplaceEdges(ctx, 100, nil, 60*time.Second); err != nil {
		t.Fatalf("ReplaceEdges(nil): %v", err)
	}
	got, err = store.ListEdges(ctx)
	if err != nil {
		t.Fatalf("ListEdges after clear: %v", err)
	}
	want = []Edge{{From: 200, To: 1, RTTms: 7}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListEdges after nil replacement = %+v, want %+v", got, want)
	}

	// An empty slice is also a complete empty set and must not error.
	if err := store.ReplaceEdges(ctx, 100, []Edge{}, 60*time.Second); err != nil {
		t.Fatalf("ReplaceEdges(empty): %v", err)
	}
	got, err = store.ListEdges(ctx)
	if err != nil {
		t.Fatalf("ListEdges after empty replacement: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListEdges after empty replacement = %+v, want %+v", got, want)
	}
}

func TestReplaceEdgesRefreshesTTL(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()

	if err := store.ReplaceEdges(ctx, 10, []Edge{{From: 10, To: 20}}, 30*time.Second); err != nil {
		t.Fatalf("ReplaceEdges: %v", err)
	}
	mr.FastForward(20 * time.Second)
	if err := store.ReplaceEdges(ctx, 10, []Edge{{From: 10, To: 20}, {From: 10, To: 30}}, 30*time.Second); err != nil {
		t.Fatalf("ReplaceEdges refresh: %v", err)
	}
	mr.FastForward(15 * time.Second) // the refreshed set has 15s left

	got, err := store.ListEdges(ctx)
	if err != nil {
		t.Fatalf("ListEdges: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("ListEdges after 15s of refreshed 30s TTL = %+v, want 2 edges", got)
	}

	mr.FastForward(20 * time.Second)
	got, err = store.ListEdges(ctx)
	if err != nil {
		t.Fatalf("ListEdges: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ListEdges after refreshed TTL expiry = %+v, want empty", got)
	}
}

func TestListEdgesDropsMalformedValues(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()

	if err := store.ReplaceEdges(ctx, 1, []Edge{{From: 1, To: 2, RTTms: 1}}, time.Minute); err != nil {
		t.Fatalf("ReplaceEdges: %v", err)
	}
	if err := mr.Set(edgeKey(1, 3), "not-json"); err != nil {
		t.Fatalf("miniredis.Set: %v", err)
	}
	if err := mr.Set(edgeKey(1, 4), `{"from":5,"to":4,"rtt_ms":1}`); err != nil {
		t.Fatalf("miniredis.Set: %v", err)
	}
	if err := mr.Set(edgeKey(1, 5), `null`); err != nil {
		t.Fatalf("miniredis.Set: %v", err)
	}
	if err := mr.Set(EdgePrefix+"oops", `{"from":1,"to":2}`); err != nil {
		t.Fatalf("miniredis.Set: %v", err)
	}
	if err := mr.Set(edgeKey(1, 6), `{"from":1,"to":6,"rtt_ms":4,"loss":0.1,"jitter":0.2,"cost":0.3,"updated":99}`); err != nil {
		t.Fatalf("miniredis.Set: %v", err)
	}
	for _, member := range []string{"1:3", "1:4", "1:5", "1:6"} {
		if err := store.client.ZAdd(ctx, edgeIndexKey, redis.Z{Score: float64(time.Now().Add(time.Minute).UnixMilli()), Member: member}).Err(); err != nil {
			t.Fatalf("ZAdd(%s): %v", member, err)
		}
	}

	got, err := store.ListEdges(ctx)
	if err != nil {
		t.Fatalf("ListEdges: %v", err)
	}
	want := []Edge{
		{From: 1, To: 2, RTTms: 1},
		{From: 1, To: 6, RTTms: 4, Loss: 0.1, Jitter: 0.2, Cost: 0.3, Updated: 99},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListEdges = %+v, want %+v", got, want)
	}
}

func TestClearNode(t *testing.T) {
	store, mr := newTestStore(t)
	ctx := context.Background()

	for _, id := range []uint32{100, 200, 201} {
		if err := store.TouchPresence(ctx, id, time.Minute); err != nil {
			t.Fatalf("TouchPresence(%d): %v", id, err)
		}
	}
	if err := store.ReplaceEdges(ctx, 100, []Edge{
		{From: 100, To: 200},
		{From: 100, To: 300},
	}, time.Minute); err != nil {
		t.Fatalf("ReplaceEdges(100): %v", err)
	}
	if err := store.ReplaceEdges(ctx, 200, []Edge{{From: 200, To: 100}}, time.Minute); err != nil {
		t.Fatalf("ReplaceEdges(200): %v", err)
	}

	if err := store.ClearNode(ctx, 100); err != nil {
		t.Fatalf("ClearNode(100): %v", err)
	}

	presence, err := store.ListPresence(ctx)
	if err != nil {
		t.Fatalf("ListPresence: %v", err)
	}
	if len(presence) != 2 || !presence[200] || !presence[201] {
		t.Fatalf("ListPresence after ClearNode = %v, want nodes 200 and 201", presence)
	}
	if mr.Exists(presenceKey(100)) {
		t.Fatal("presence key for 100 still exists after ClearNode")
	}
	for _, key := range []string{edgeKey(100, 200), edgeKey(100, 300)} {
		if mr.Exists(key) {
			t.Fatalf("edge key %s still exists after ClearNode", key)
		}
	}
	if !mr.Exists(edgeKey(200, 100)) {
		t.Fatal("ClearNode removed an edge reported by another node")
	}
	edges, err := store.ListEdges(ctx)
	if err != nil {
		t.Fatalf("ListEdges: %v", err)
	}
	if len(edges) != 1 || edges[0].From != 200 || edges[0].To != 100 {
		t.Fatalf("ListEdges after ClearNode = %+v, want only 200->100", edges)
	}

	if err := store.ClearNode(ctx, 999); err != nil {
		t.Fatalf("ClearNode for a missing node: %v", err)
	}

	if err := store.ClearNode(ctx, 200); err != nil {
		t.Fatalf("ClearNode(200): %v", err)
	}
	edges, err = store.ListEdges(ctx)
	if err != nil {
		t.Fatalf("ListEdges: %v", err)
	}
	if len(edges) != 0 {
		t.Fatalf("ListEdges after clearing 200 = %+v, want empty", edges)
	}
	presence, err = store.ListPresence(ctx)
	if err != nil {
		t.Fatalf("ListPresence: %v", err)
	}
	if len(presence) != 1 || !presence[201] {
		t.Fatalf("ListPresence after clearing 200 = %v, want only 201", presence)
	}
}

func TestListEdgesIsSorted(t *testing.T) {
	store, _ := newTestStore(t)
	ctx := context.Background()

	if err := store.ReplaceEdges(ctx, 1, []Edge{{From: 1, To: 8}, {From: 1, To: 4}}, time.Minute); err != nil {
		t.Fatalf("ReplaceEdges(1): %v", err)
	}
	if err := store.ReplaceEdges(ctx, 2, []Edge{{From: 2, To: 9}, {From: 2, To: 3}}, time.Minute); err != nil {
		t.Fatalf("ReplaceEdges(2): %v", err)
	}

	got, err := store.ListEdges(ctx)
	if err != nil {
		t.Fatalf("ListEdges: %v", err)
	}
	want := []Edge{{From: 1, To: 4}, {From: 1, To: 8}, {From: 2, To: 3}, {From: 2, To: 9}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListEdges = %+v, want sorted %+v", got, want)
	}
}
