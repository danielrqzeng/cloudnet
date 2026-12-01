package session

import (
	"context"
	"fmt"
	"time"
)

// Bucket is one 1-second session sample.
type Bucket struct {
	// NodeID and Session identify the session.
	NodeID  uint32 `json:"node_id"`
	Session uint64 `json:"session"`
	// Start is the bucket start time.
	Start time.Time `json:"start"`
	// Direction is up or down.
	Direction string `json:"direction"`
	// Bytes and Packets are the bucket totals.
	Bytes   uint64 `json:"bytes"`
	Packets uint64 `json:"packets"`
	// Loss, RTTms and JitterMs are the bucket quality metrics.
	Loss     float64 `json:"loss"`
	RTTms    float64 `json:"rtt_ms"`
	JitterMs float64 `json:"jitter_ms"`
	// Retransmits and SeqGap are transport counters.
	Retransmits uint64 `json:"retransmits"`
	SeqGap      uint64 `json:"seq_gap"`
}

// PathStat is one per-path transport sample.
type PathStat struct {
	// NodeID and Session identify the session.
	NodeID  uint32 `json:"node_id"`
	Session uint64 `json:"session"`
	// Addr and Scope identify the path and its network scope.
	Addr  string `json:"addr"`
	Scope string `json:"scope,omitempty"`
	// RTTms is the smoothed path RTT.
	RTTms float64 `json:"rtt_ms"`
	// Primary marks the active path.
	Primary bool `json:"primary"`
	// Switches counts primary-path switches.
	Switches uint64 `json:"switches"`
	// Sent, Retransmits, Failures and InFlight are transport counters.
	Sent        uint64 `json:"sent"`
	Retransmits uint64 `json:"retransmits"`
	Failures    uint64 `json:"failures"`
	InFlight    uint64 `json:"in_flight"`
	// BWKBps, CWND, CoupledCWND and RTOms are congestion-control state.
	BWKBps      float64 `json:"bw_kbps"`
	CWND        uint64  `json:"cwnd"`
	CoupledCWND uint64  `json:"coupled_cwnd"`
	RTOms       float64 `json:"rto_ms"`
	// Updated is the last sample time.
	Updated time.Time `json:"updated"`
}

// Batch is one session telemetry upload.
type Batch struct {
	// Stats are session summaries.
	Stats []Stats `json:"stats,omitempty"`
	// Buckets are one-second session samples.
	Buckets []Bucket `json:"buckets,omitempty"`
	// Paths are per-path transport samples.
	Paths []PathStat `json:"paths,omitempty"`
}

// Filter selects session records.
type Filter struct {
	// NodeID optionally filters by node.
	NodeID uint32
	// Since optionally filters by start time.
	Since time.Time
	// Limit bounds the number of results.
	Limit int
}

// Store persists session telemetry.
type Store interface {
	Ingest(ctx context.Context, batch Batch) error
	List(ctx context.Context, filter Filter) ([]Stats, error)
	Get(ctx context.Context, id string) (Stats, []Bucket, error)
	Paths(ctx context.Context, session uint64) ([]PathStat, error)
	Cleanup(ctx context.Context, before time.Time) error
	Close() error
}

// ID is stable across API and storage.
func (s Stats) ID() string {
	return fmt.Sprintf("%d-%d", s.NodeID, s.Session)
}

// ID is the stable bucket join key.
func (b Bucket) ID() string {
	return fmt.Sprintf("%d-%d", b.NodeID, b.Session)
}
