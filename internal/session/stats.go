package session

import "time"

// Stats is a closed data-channel summary written by the ingress proxy.
type Stats struct {
	Session     uint64    `json:"session"`
	NodeID      uint32    `json:"node_id"`
	SrcNode     uint32    `json:"src_node"`
	DstNode     uint32    `json:"dst_node"`
	Port        uint16    `json:"port"`
	Scheme      string    `json:"scheme"`
	Scope       string    `json:"scope,omitempty"`
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	DurationMS  int64     `json:"duration_ms"`
	BytesIn     uint64    `json:"bytes_in"`
	BytesOut    uint64    `json:"bytes_out"`
	RTTms       float64   `json:"rtt_ms,omitempty"`
	Loss        float64   `json:"loss,omitempty"`
	CloseReason string    `json:"close_reason"`
}

// Key returns the storage key for a session summary.
func (s Stats) Key(prefix string) string {
	return prefix + "/sessions/" + itoa(s.NodeID) + "/" + itoa64(s.Session)
}
