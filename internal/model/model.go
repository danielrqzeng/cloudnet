package model

import (
	"fmt"
	"net"
	"strings"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

// PortRange is an inclusive [Start, End] range.
type PortRange struct {
	Start uint16 `json:"start"`
	End   uint16 `json:"end"`
}

// ServiceCapability advertises what an endpoint can proxy.
// Ports are the listening range for inbound traffic and the source-port
// range for outbound traffic.
type ServiceCapability struct {
	Scheme      string      `json:"scheme"` // tcp / udp
	Ports       []PortRange `json:"ports"`
	ActivePorts []uint16    `json:"active_ports,omitempty"`
}

// Inner is the node's underlay connectivity for overlay links.
type Inner struct {
	Scheme         string `json:"scheme"` // quic / tcp / ws
	ExternalAddr   string `json:"external_addr"`
	InternalAddr   string `json:"internal_addr"`
	WSExternalAddr string `json:"ws_external_addr,omitempty"`
	WSInternalAddr string `json:"ws_internal_addr,omitempty"`
}

// NodeRegistration is the record a node writes to etcd.
type NodeRegistration struct {
	ID      string              `json:"id"`
	Index   uint32              `json:"index"`
	Labels  map[string]string   `json:"labels,omitempty"`
	Inner   Inner               `json:"inner"`
	Service []ServiceCapability `json:"service,omitempty"`
}

// Validate checks required fields and supported transports.
func (r NodeRegistration) Validate() error {
	if r.ID == "" {
		return fmt.Errorf("id is required")
	}
	if r.Inner.Scheme != types.TransportQUIC && r.Inner.Scheme != types.TransportTCP && r.Inner.Scheme != types.TransportWS {
		return fmt.Errorf("inner.scheme must be quic, tcp, or ws")
	}
	for name, addr := range map[string]string{
		"external_addr":    r.Inner.ExternalAddr,
		"internal_addr":    r.Inner.InternalAddr,
		"ws_external_addr": r.Inner.WSExternalAddr,
		"ws_internal_addr": r.Inner.WSInternalAddr,
	} {
		if addr == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(addr); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	for i, s := range r.Service {
		if s.Scheme != types.NetworkTCP && s.Scheme != types.NetworkUDP {
			return fmt.Errorf("service[%d].scheme must be tcp or udp", i)
		}
		if len(s.Ports) == 0 {
			return fmt.Errorf("service[%d].ports is empty", i)
		}
		for _, p := range s.Ports {
			if p.Start == 0 || p.End == 0 || p.Start > p.End {
				return fmt.Errorf("service[%d] invalid port range %d-%d", i, p.Start, p.End)
			}
		}
	}
	return nil
}

// MatchLabels reports whether every filter key/value is present.
func (r NodeRegistration) MatchLabels(filter map[string]string) bool {
	for k, v := range filter {
		if r.Labels[k] != v {
			return false
		}
	}
	return true
}

// NormalizeScheme canonicalizes a transport name.
func NormalizeScheme(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
