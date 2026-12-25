// Package controlproto contains the JSON wire types shared by the manager and
// node control clients. It has no storage or transport dependencies.
package controlproto

import (
	"encoding/json"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

// Edge is one directed link measurement reported by its source node.
type Edge struct {
	From    uint32  `json:"from"`
	To      uint32  `json:"to"`
	RTTms   float64 `json:"rtt_ms"`
	Loss    float64 `json:"loss"`
	Jitter  float64 `json:"jitter"`
	Cost    float64 `json:"cost"`
	Updated int64   `json:"updated"`
}

// Ack confirms that a node has durably applied a command.
type Ack struct {
	CommandID string `json:"command_id"`
	OK        bool   `json:"ok"`
	Result    string `json:"result,omitempty"`
}

// State is the node's own drain state at sync time.
type State struct {
	Draining bool `json:"draining"`
}

// SyncRequest is the data object for POST /cloudnet/node/api/v1/sync.
// Node is optional after first registration. Edges is the complete set of
// directed edges currently measured by this node (empty deletes old edges).
type SyncRequest struct {
	Node            *model.NodeRegistration `json:"node,omitempty"`
	ConfigRevision  int64                   `json:"config_revision,omitempty"`
	TopologyVersion string                  `json:"topology_version,omitempty"`
	State           State                   `json:"state"`
	EdgeTTLSeconds  int                     `json:"edge_ttl_seconds,omitempty"`
	Edges           []Edge                  `json:"edges"`
	Acks            []Ack                   `json:"acks,omitempty"`
}

// ConfigSnapshot is the complete dynamic config at a revision.
type ConfigSnapshot struct {
	Revision int64             `json:"revision"`
	Values   map[string]string `json:"values"`
}

// TopologySnapshot contains all online nodes and their directed edges.
type TopologySnapshot struct {
	Version string                   `json:"version"`
	Nodes   []model.NodeRegistration `json:"nodes"`
	Edges   []Edge                   `json:"edges"`
}

// Draining is a currently draining node's exposure window.
type Draining struct {
	NodeID  uint32 `json:"node_id"`
	CloseAt int64  `json:"close_at"`
	ExitAt  int64  `json:"exit_at"`
}

// Command is a durable manager-issued command (drain/undrain).
type Command struct {
	ID     string          `json:"id"`
	Seq    int64           `json:"seq"`
	Kind   string          `json:"kind"`
	Params json.RawMessage `json:"params"`
}

// SyncResponse is the data object for POST /cloudnet/node/api/v1/sync.
// Topology is a sanitized projection: it never contains service/access,
// inner transport, or IP fields.
type SyncResponse struct {
	ServerTime       int64                        `json:"server_time"`
	SyncAfterSeconds int                          `json:"sync_after_seconds"`
	Config           *ConfigSnapshot              `json:"config,omitempty"`
	Topology         *model.EmbedTopologySnapshot `json:"topology,omitempty"`
	Draining         []Draining                   `json:"draining"`
	Commands         []Command                    `json:"commands"`
}

// ProxyPeersResponse is the data object for POST
// /cloudnet/node/api/v1/proxy-peers. It contains only network discovery
// fields for proxy nodes.
type ProxyPeersResponse struct {
	Nodes []model.NodeRegistration `json:"nodes"`
}

// StatRow is a traffic or session aggregate outbox row.
type StatRow struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Bucket    int64  `json:"bucket"`
	Direction string `json:"direction,omitempty"`
	FromNode  uint32 `json:"from_node,omitempty"`
	ToNode    uint32 `json:"to_node,omitempty"`
	Type      string `json:"type,omitempty"`
	Created   uint64 `json:"created,omitempty"`
	Closed    uint64 `json:"closed,omitempty"`
	Packets   uint64 `json:"packets,omitempty"`
	Bytes     uint64 `json:"bytes,omitempty"`
}

// StatsRequest is the data object for POST /cloudnet/node/api/v1/stats.
type StatsRequest struct {
	Rows []StatRow `json:"rows"`
}

// StatsResponse reports how many rows were accepted (including duplicates).
type StatsResponse struct {
	Accepted int `json:"accepted"`
}

// ControlTokenFile is written by join and read by node control clients.
const ControlTokenFile = "control-token"

// Presence is the small value stored in Redis for each online node.
type Presence struct {
	NodeID  uint32 `json:"node_id"`
	Updated int64  `json:"updated"`
}

// EdgeTTLSeconds is the recommended edge TTL (3x probe interval), bounded.
func EdgeTTLSeconds(probeSeconds int) int {
	if probeSeconds <= 0 {
		probeSeconds = 30
	}
	ttl := probeSeconds * 3
	if ttl < 30 {
		ttl = 30
	}
	if ttl > 600 {
		ttl = 600
	}
	return ttl
}
