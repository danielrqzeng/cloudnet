package session

import (
	"context"
	"fmt"
	"time"
)

type Bucket struct {
	NodeID      uint32    `json:"node_id"`
	Session     uint64    `json:"session"`
	Start       time.Time `json:"start"`
	Direction   string    `json:"direction"` // up / down
	Bytes       uint64    `json:"bytes"`
	Packets     uint64    `json:"packets"`
	Loss        float64   `json:"loss"`
	RTTms       float64   `json:"rtt_ms"`
	JitterMs    float64   `json:"jitter_ms"`
	Retransmits uint64    `json:"retransmits"`
	SeqGap      uint64    `json:"seq_gap"`
}

type PathStat struct {
	NodeID      uint32    `json:"node_id"`
	Session     uint64    `json:"session"`
	Addr        string    `json:"addr"`
	Scope       string    `json:"scope,omitempty"`
	RTTms       float64   `json:"rtt_ms"`
	Primary     bool      `json:"primary"`
	Switches    uint64    `json:"switches"`
	Sent        uint64    `json:"sent"`
	Retransmits uint64    `json:"retransmits"`
	Failures    uint64    `json:"failures"`
	InFlight    uint64    `json:"in_flight"`
	BWKBps      float64   `json:"bw_kbps"`
	CWND        uint64    `json:"cwnd"`
	CoupledCWND uint64    `json:"coupled_cwnd"`
	RTOms       float64   `json:"rto_ms"`
	Updated     time.Time `json:"updated"`
}

type Batch struct {
	Stats   []Stats    `json:"stats,omitempty"`
	Buckets []Bucket   `json:"buckets,omitempty"`
	Paths   []PathStat `json:"paths,omitempty"`
}

type Filter struct {
	NodeID uint32
	Since  time.Time
	Limit  int
}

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

func (b Bucket) ID() string {
	return fmt.Sprintf("%d-%d", b.NodeID, b.Session)
}
