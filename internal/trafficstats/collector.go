// Package trafficstats 把节点按 5 分钟桶累计的流量写入 configstore.KV。
//
// Collector 只在内存里保留尚未 flush 的增量：Add 按
// (direction, from, to) 累加，Flush 用调用方传入的 now 计算当前 5 分钟桶，
// 再以确定性顺序写入 KV。包内不读取系统时钟、不启动 goroutine，
// 这样 flush 周期和测试时间都由调用方控制。
//
// 由于 Add 没有时间参数，两次 Flush 之间累加的增量会统一记入
// 本次 Flush 的 now 所在桶；调用方按 5 分钟边界周期调用 Flush
// 即可让误差不超过一个 flush 周期。
package trafficstats

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// Direction 是流量的方向。
type Direction string

const (
	// DirIn 表示进入本节点的流量。
	DirIn Direction = "in"
	// DirOut 表示离开本节点的流量。
	DirOut Direction = "out"
)

// BucketSeconds 是一个流量桶的秒数。
const BucketSeconds int64 = 300

// flowKey 是一个尚未 flush 的流量三元组。
type flowKey struct {
	dir  Direction
	from uint32
	to   uint32
}

// counter 是一个三元组累计的包数和字节数。
type counter struct {
	packets uint64
	bytes   uint64
}

// value 是写入 KV 的 JSON 值。
type value struct {
	Packets uint64 `json:"packets"`
	Bytes   uint64 `json:"bytes"`
}

// Collector 收集一个节点尚未 flush 的流量增量，可并发调用 Add。
type Collector struct {
	node uint32

	mu      sync.Mutex
	pending map[flowKey]counter

	// flushMu 串行化 Flush，避免并发 flush 重复写入同一批数据。
	flushMu sync.Mutex
}

// NewCollector 创建一个节点流量收集器。
func NewCollector(node uint32) *Collector {
	return &Collector{
		node:    node,
		pending: make(map[flowKey]counter),
	}
}

// Add 累加一条流量记录。
//
// 同一个 (dir, from, to) 在下次 Flush 前会合并；Add 是线程安全的。
func (c *Collector) Add(dir Direction, from, to uint32, packets, bytes uint64) {
	key := flowKey{dir: dir, from: from, to: to}
	c.mu.Lock()
	cur := c.pending[key]
	cur.packets += packets
	cur.bytes += bytes
	c.pending[key] = cur
	c.mu.Unlock()
}

// Bucket 返回 ts 所在的 5 分钟桶起点（Unix 秒，向下取整到 300 秒）。
func Bucket(ts time.Time) int64 {
	sec := ts.Unix()
	bucket := sec / BucketSeconds
	// Go 的整数除法向零截断；Unix 秒为负时需要再减一才是向下取整。
	if sec%BucketSeconds < 0 {
		bucket--
	}
	return bucket * BucketSeconds
}

// Pending 返回尚未 flush 的条目数，主要用于测试。
func (c *Collector) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending)
}

// Flush 把当前所有未 flush 的增量写入 KV。
//
// 数据按 Bucket(now) 归桶，键为
// {prefix}/traffic/{node}/{bucket}/{dir}/{from}/{to}，值为
// {"packets":N,"bytes":M}。写入顺序固定（先 in 后 out，再按 from、to 升序）。
// 单个条目写入成功后立即从内存删除；Put 失败时该条目及之后的条目保留，
// 下次 Flush 可以重试。若 KV 中已存在同一键，则在其值上累加，
// 因此同一个桶多次 Flush 不会覆盖已经落盘的计数。
func (c *Collector) Flush(ctx context.Context, kv configstore.KV, prefix string, now time.Time) error {
	bucket := Bucket(now)
	prefix = resolvePrefix(prefix)

	c.flushMu.Lock()
	defer c.flushMu.Unlock()

	keys, snapshot := c.snapshot()
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].dir != keys[j].dir {
			return keys[i].dir < keys[j].dir
		}
		if keys[i].from != keys[j].from {
			return keys[i].from < keys[j].from
		}
		return keys[i].to < keys[j].to
	})

	for _, key := range keys {
		written := snapshot[key]
		kvKey := statsKey(prefix, c.node, bucket, key)

		v := value{Packets: written.packets, Bytes: written.bytes}
		existing, ok, err := kv.Get(ctx, kvKey)
		if err != nil {
			return fmt.Errorf("trafficstats: read %s: %w", kvKey, err)
		}
		if ok && existing != "" {
			var prev value
			if err := json.Unmarshal([]byte(existing), &prev); err != nil {
				return fmt.Errorf("trafficstats: decode %s: %w", kvKey, err)
			}
			v.Packets += prev.Packets
			v.Bytes += prev.Bytes
		}
		encoded, err := json.Marshal(v)
		if err != nil {
			// value 只包含两个 uint64，Marshal 实际上不会失败。
			return fmt.Errorf("trafficstats: encode %s: %w", kvKey, err)
		}
		if err := kv.Put(ctx, kvKey, string(encoded)); err != nil {
			return fmt.Errorf("trafficstats: write %s: %w", kvKey, err)
		}
		c.discard(key, written)
	}
	return nil
}

// snapshot 复制一份待写入视图，避免在 KV 调用期间长时间持有 mu。
func (c *Collector) snapshot() ([]flowKey, map[flowKey]counter) {
	c.mu.Lock()
	defer c.mu.Unlock()

	keys := make([]flowKey, 0, len(c.pending))
	snapshot := make(map[flowKey]counter, len(c.pending))
	for key, cur := range c.pending {
		keys = append(keys, key)
		snapshot[key] = cur
	}
	return keys, snapshot
}

// discard 从内存扣掉已经成功写入的快照；期间并发 Add 的新增量会保留。
func (c *Collector) discard(key flowKey, written counter) {
	c.mu.Lock()
	defer c.mu.Unlock()

	cur, ok := c.pending[key]
	if !ok {
		return
	}
	cur.packets -= written.packets
	cur.bytes -= written.bytes
	if cur.packets == 0 && cur.bytes == 0 {
		delete(c.pending, key)
		return
	}
	c.pending[key] = cur
}

// resolvePrefix 在 prefix 为空时回退到默认前缀，并去掉末尾斜杠。
func resolvePrefix(prefix string) string {
	if prefix == "" {
		prefix = types.DefaultPrefix
	}
	return strings.TrimRight(prefix, "/")
}

// statsKey 生成一个流量桶的 KV 键。
func statsKey(prefix string, node uint32, bucket int64, key flowKey) string {
	return fmt.Sprintf("%s/traffic/%d/%d/%s/%d/%d",
		prefix, node, bucket, key.dir, key.from, key.to)
}
