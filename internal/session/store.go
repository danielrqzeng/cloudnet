package session

import (
	"context"
	"fmt"
	"time"
)

// Bucket 是一条 1 秒的会话采样。
type Bucket struct {
	// NodeID 和 Session 标识该会话。
	NodeID  uint32 `json:"node_id"`
	Session uint64 `json:"session"`
	// Start 是桶的起始时间。
	Start time.Time `json:"start"`
	// Direction 表示上行或下行。
	Direction string `json:"direction"`
	// Bytes 和 Packets 是桶内的总计。
	Bytes   uint64 `json:"bytes"`
	Packets uint64 `json:"packets"`
	// Loss、RTTms 和 JitterMs 是桶的质量指标。
	Loss     float64 `json:"loss"`
	RTTms    float64 `json:"rtt_ms"`
	JitterMs float64 `json:"jitter_ms"`
	// Retransmits 和 SeqGap 是传输计数器。
	Retransmits uint64 `json:"retransmits"`
	SeqGap      uint64 `json:"seq_gap"`
}

// PathStat 是一条按路径的传输采样。
type PathStat struct {
	// NodeID 和 Session 标识该会话。
	NodeID  uint32 `json:"node_id"`
	Session uint64 `json:"session"`
	// Addr 和 Scope 标识路径及其网络作用域。
	Addr  string `json:"addr"`
	Scope string `json:"scope,omitempty"`
	// RTTms 是平滑后的路径 RTT。
	RTTms float64 `json:"rtt_ms"`
	// Primary 标记活动路径。
	Primary bool `json:"primary"`
	// Switches 统计主路径切换次数。
	Switches uint64 `json:"switches"`
	// Sent、Retransmits、Failures 和 InFlight 是传输计数器。
	Sent        uint64 `json:"sent"`
	Retransmits uint64 `json:"retransmits"`
	Failures    uint64 `json:"failures"`
	InFlight    uint64 `json:"in_flight"`
	// BWKBps、CWND、CoupledCWND 和 RTOms 是拥塞控制状态。
	BWKBps      float64 `json:"bw_kbps"`
	CWND        uint64  `json:"cwnd"`
	CoupledCWND uint64  `json:"coupled_cwnd"`
	RTOms       float64 `json:"rto_ms"`
	// Updated 是最近一次采样时间。
	Updated time.Time `json:"updated"`
}

// Batch 是一次会话遥测上传。
type Batch struct {
	// Stats 是会话摘要。
	Stats []Stats `json:"stats,omitempty"`
	// Buckets 是 1 秒粒度的会话采样。
	Buckets []Bucket `json:"buckets,omitempty"`
	// Paths 是按路径的传输采样。
	Paths []PathStat `json:"paths,omitempty"`
}

// Filter 用于筛选会话记录。
type Filter struct {
	// NodeID 可选地按节点筛选。
	NodeID uint32
	// Since 可选地按起始时间筛选。
	Since time.Time
	// Limit 限制结果数量。
	Limit int
}

// Store 持久化会话遥测数据。
type Store interface {
	Ingest(ctx context.Context, batch Batch) error
	List(ctx context.Context, filter Filter) ([]Stats, error)
	Get(ctx context.Context, id string) (Stats, []Bucket, error)
	Paths(ctx context.Context, session uint64) ([]PathStat, error)
	Cleanup(ctx context.Context, before time.Time) error
	Close() error
}

// ID 在 API 和存储之间保持稳定。
func (s Stats) ID() string {
	return fmt.Sprintf("%d-%d", s.NodeID, s.Session)
}

// ID 是稳定的桶关联键。
func (b Bucket) ID() string {
	return fmt.Sprintf("%d-%d", b.NodeID, b.Session)
}
