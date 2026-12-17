// Package sessionstats 按会话创建时间所在的 5 分钟桶聚合并上报 endpoint 会话统计。
package sessionstats

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

const bucketSeconds int64 = 300

type delta struct {
	created         uint64
	closed          uint64
	selfPackets     uint64
	selfBytes       uint64
	externalPackets uint64
	externalBytes   uint64
}

func (d delta) empty() bool {
	return d.created == 0 && d.closed == 0 &&
		d.selfPackets == 0 && d.selfBytes == 0 &&
		d.externalPackets == 0 && d.externalBytes == 0
}

type sessionValue struct {
	Created uint64 `json:"created"`
	Closed  uint64 `json:"closed"`
}

type bytesValue struct {
	Packets uint64 `json:"packets"`
	Bytes   uint64 `json:"bytes"`
}

// Collector 收集一个 endpoint 节点尚未写入 KV 的会话统计。
type Collector struct {
	nodeID uint32
	now    func() time.Time

	mu      sync.Mutex
	pending map[int64]*delta

	flushMu sync.Mutex
}

// NewCollector 创建使用系统时钟的收集器。
func NewCollector(nodeID uint32) *Collector {
	return NewCollectorWithClock(nodeID, time.Now)
}

// NewCollectorWithClock 创建使用指定时钟的收集器，便于测试。
func NewCollectorWithClock(nodeID uint32, now func() time.Time) *Collector {
	if now == nil {
		now = time.Now
	}
	return &Collector{
		nodeID:  nodeID,
		now:     now,
		pending: make(map[int64]*delta),
	}
}

func bucketOf(unix int64) int64 {
	b := unix / bucketSeconds
	if unix%bucketSeconds < 0 {
		b--
	}
	return b * bucketSeconds
}

func (c *Collector) normalize(createdAt int64) int64 {
	now := c.now().Unix()
	if createdAt <= 0 || createdAt > now+300 {
		createdAt = now
	}
	return bucketOf(createdAt)
}

// Start 开始一个会话，并立即计入会话创建数。createdAt 缺失、非正数或
// 比当前时间晚超过 300 秒时，使用收集器当前时间归桶。
func (c *Collector) Start(createdAt int64) *Session {
	bucket := c.normalize(createdAt)
	c.mu.Lock()
	d := c.bucketLocked(bucket)
	d.created++
	c.mu.Unlock()
	return &Session{collector: c, bucket: bucket}
}

func (c *Collector) bucketLocked(bucket int64) *delta {
	d := c.pending[bucket]
	if d == nil {
		d = &delta{}
		c.pending[bucket] = d
	}
	return d
}

// Session 是一个通过 Start 创建的会话句柄。
type Session struct {
	collector *Collector
	bucket    int64
	closed    bool
}

// AddSelf 增加 embed 返回方向的包数和字节数。
func (s *Session) AddSelf(packets, bytes uint64) {
	if s == nil || s.collector == nil {
		return
	}
	c := s.collector
	c.mu.Lock()
	if !s.closed {
		d := c.bucketLocked(s.bucket)
		d.selfPackets += packets
		d.selfBytes += bytes
	}
	c.mu.Unlock()
}

// AddExternal 增加网外方向进入 embed 的包数和字节数。
func (s *Session) AddExternal(packets, bytes uint64) {
	if s == nil || s.collector == nil {
		return
	}
	c := s.collector
	c.mu.Lock()
	if !s.closed {
		d := c.bucketLocked(s.bucket)
		d.externalPackets += packets
		d.externalBytes += bytes
	}
	c.mu.Unlock()
}

// Close 结束会话；重复调用是幂等的。
func (s *Session) Close() {
	if s == nil || s.collector == nil {
		return
	}
	c := s.collector
	c.mu.Lock()
	if !s.closed {
		s.closed = true
		d := c.bucketLocked(s.bucket)
		d.closed++
	}
	c.mu.Unlock()
}

// Pending 返回当前有未写增量的桶数，主要用于测试和诊断。
func (c *Collector) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, d := range c.pending {
		if !d.empty() {
			n++
		}
	}
	return n
}

// Flush 写入早于当前 5 分钟桶的脏桶。每个桶按 session/self/external
// 顺序写入，Put 成功后才扣除对应增量；任一步失败都会保留未写增量。
func (c *Collector) Flush(ctx context.Context, kv configstore.KV, prefix string, now time.Time) error {
	prefix = resolvePrefix(prefix)
	current := bucketOf(now.Unix())

	c.flushMu.Lock()
	defer c.flushMu.Unlock()

	c.mu.Lock()
	buckets := make([]int64, 0, len(c.pending))
	snap := make(map[int64]delta, len(c.pending))
	for bucket, d := range c.pending {
		if bucket < current && !d.empty() {
			buckets = append(buckets, bucket)
			snap[bucket] = *d
		}
	}
	c.mu.Unlock()
	sort.Slice(buckets, func(i, j int) bool { return buckets[i] < buckets[j] })

	for _, bucket := range buckets {
		d := snap[bucket]
		if d.created != 0 || d.closed != 0 {
			if err := addSessionJSON(ctx, kv, statKey(prefix, bucket, c.nodeID, "session"), d.created, d.closed); err != nil {
				return err
			}
			c.discard(bucket, delta{created: d.created, closed: d.closed})
		}
		if d.selfPackets != 0 || d.selfBytes != 0 {
			if err := addBytesJSON(ctx, kv, statKey(prefix, bucket, c.nodeID, "self"), d.selfPackets, d.selfBytes); err != nil {
				return err
			}
			c.discard(bucket, delta{selfPackets: d.selfPackets, selfBytes: d.selfBytes})
		}
		if d.externalPackets != 0 || d.externalBytes != 0 {
			if err := addBytesJSON(ctx, kv, statKey(prefix, bucket, c.nodeID, "external"), d.externalPackets, d.externalBytes); err != nil {
				return err
			}
			c.discard(bucket, delta{externalPackets: d.externalPackets, externalBytes: d.externalBytes})
		}
		c.mu.Lock()
		if d := c.pending[bucket]; d != nil && d.empty() {
			delete(c.pending, bucket)
		}
		c.mu.Unlock()
	}
	return nil
}

func addSessionJSON(ctx context.Context, kv configstore.KV, key string, created, closed uint64) error {
	raw, ok, err := kv.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("sessionstats: read %s: %w", key, err)
	}
	existing := sessionValue{}
	if ok && raw != "" {
		if err := json.Unmarshal([]byte(raw), &existing); err != nil {
			return fmt.Errorf("sessionstats: decode %s: %w", key, err)
		}
	}
	existing.Created += created
	existing.Closed += closed
	encoded, err := json.Marshal(existing)
	if err != nil {
		return fmt.Errorf("sessionstats: encode %s: %w", key, err)
	}
	if err := kv.Put(ctx, key, string(encoded)); err != nil {
		return fmt.Errorf("sessionstats: write %s: %w", key, err)
	}
	return nil
}

func addBytesJSON(ctx context.Context, kv configstore.KV, key string, packets, bytes uint64) error {
	raw, ok, err := kv.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("sessionstats: read %s: %w", key, err)
	}
	existing := bytesValue{}
	if ok && raw != "" {
		if err := json.Unmarshal([]byte(raw), &existing); err != nil {
			return fmt.Errorf("sessionstats: decode %s: %w", key, err)
		}
	}
	existing.Packets += packets
	existing.Bytes += bytes
	encoded, err := json.Marshal(existing)
	if err != nil {
		return fmt.Errorf("sessionstats: encode %s: %w", key, err)
	}
	if err := kv.Put(ctx, key, string(encoded)); err != nil {
		return fmt.Errorf("sessionstats: write %s: %w", key, err)
	}
	return nil
}

func (c *Collector) discard(bucket int64, written delta) {
	c.mu.Lock()
	defer c.mu.Unlock()
	d := c.pending[bucket]
	if d == nil {
		return
	}
	d.created -= written.created
	d.closed -= written.closed
	d.selfPackets -= written.selfPackets
	d.selfBytes -= written.selfBytes
	d.externalPackets -= written.externalPackets
	d.externalBytes -= written.externalBytes
}

func statKey(prefix string, bucket int64, nodeID uint32, kind string) string {
	return fmt.Sprintf("%s/stat/%d/%d/%s", prefix, bucket, nodeID, kind)
}

func resolvePrefix(prefix string) string {
	if prefix == "" {
		prefix = types.DefaultPrefix
	}
	return strings.TrimRight(prefix, "/")
}

// RunFlusher 在 UTC 5 分钟边界刷新，退出时尽力刷新已结束的桶。
func RunFlusher(ctx context.Context, c *Collector, kv configstore.KV, prefix string) {
	for {
		now := time.Now()
		next := now.Truncate(5 * time.Minute).Add(5 * time.Minute)
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			flushCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if err := c.Flush(flushCtx, kv, prefix, time.Now()); err != nil {
				log.Printf("sessionstats flush node=%d: %v", c.nodeID, err)
			}
			cancel()
			return
		case <-timer.C:
			if err := c.Flush(ctx, kv, prefix, time.Now()); err != nil {
				log.Printf("sessionstats flush node=%d: %v", c.nodeID, err)
			}
		}
	}
}
