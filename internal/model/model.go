package model

import (
	"fmt"
	"net"
	"strings"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

// Inner 是节点用于覆盖网络链路的底层连通信息。
type Inner struct {
	Scheme         string `json:"scheme"` // quic / tcp / ws
	ExternalAddr   string `json:"external_addr"`
	InternalAddr   string `json:"internal_addr"`
	WSExternalAddr string `json:"ws_external_addr,omitempty"`
	WSInternalAddr string `json:"ws_internal_addr,omitempty"`
}

// NodeRegistration 是节点写入控制面的记录。
type NodeRegistration struct {
	// ID 是可读节点名。
	ID string `json:"id"`
	// Index 是路由使用的数值节点 ID。
	Index uint32 `json:"index"`
	// Type 是节点类型：mgr、proxy 或 embed。
	Type string `json:"type,omitempty"`
	// Region 是节点所在地域，例如 hkg、deu。
	Region string `json:"region,omitempty"`
	// ExternalIP 和 InternalIP 是节点的公网/内网 IP。
	ExternalIP string `json:"external_ip,omitempty"`
	InternalIP string `json:"internal_ip,omitempty"`
	// Labels 是用于发现过滤的额外标签。
	Labels map[string]string `json:"labels,omitempty"`
	// Inner 是覆盖网络链路的底层连通信息。
	Inner Inner `json:"inner"`
	// Service 是本节点声明的网外网络能力；YAML 中对应 cloudnet.externalTraffic。
	Service []types.ServiceCapability `json:"service,omitempty"`
	// Access 是其他 CloudNet 节点联系本节点的方式；YAML 中对应 cloudnet.internalTraffic。
	Access []types.AccessCapability `json:"access,omitempty"`
}

// IsGateway reports whether an embed exposes gateway capabilities. A plain
// embed has neither externalTraffic nor internalTraffic and remains a service
// node only.
func (r NodeRegistration) IsGateway() bool {
	if r.Type != types.NodeTypeEmbed {
		return false
	}
	if len(r.Access) > 0 {
		return true
	}
	for _, svc := range r.Service {
		if svc.EffectiveMode() == types.ServiceModeListen {
			return true
		}
	}
	return false
}

// HasServiceCapability reports whether the embed declares at least one
// capability-mode externalTraffic entry.
func (r NodeRegistration) HasServiceCapability() bool {
	if r.Type != types.NodeTypeEmbed {
		return false
	}
	for _, svc := range r.Service {
		if svc.EffectiveMode() == types.ServiceModeCapability {
			return true
		}
	}
	return false
}

// Validate 检查必填字段和受支持的传输方式。
func (r NodeRegistration) Validate() error {
	if r.ID == "" {
		return fmt.Errorf("id is required")
	}
	if r.Type != "" && r.Type != types.NodeTypeMgr && r.Type != types.NodeTypeProxy &&
		r.Type != types.NodeTypeEmbed {
		return fmt.Errorf("type must be mgr, proxy, or embed")
	}
	for name, ip := range map[string]string{
		"external_ip": r.ExternalIP,
		"internal_ip": r.InternalIP,
	} {
		if ip != "" && net.ParseIP(ip) == nil {
			return fmt.Errorf("%s is not a valid IP", name)
		}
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
	seenService := make(map[string]struct{}, len(r.Service))
	for i, svc := range r.Service {
		if !types.ValidCapabilityID(svc.ID) {
			return fmt.Errorf("service[%d].id is required and must match [a-z0-9][a-z0-9._-]{0,63}", i)
		}
		if _, ok := seenService[svc.ID]; ok {
			return fmt.Errorf("service[%d].id %q is duplicated", i, svc.ID)
		}
		seenService[svc.ID] = struct{}{}
		if svc.Protocol != types.NetworkTCP && svc.Protocol != types.NetworkUDP && svc.Protocol != types.ServiceHTTP {
			return fmt.Errorf("service[%d].protocol must be tcp, udp, or http", i)
		}
		if !types.ValidServiceMode(svc.Mode) {
			return fmt.Errorf("service[%d].mode must be capability or listen", i)
		}
		switch svc.EffectiveDirection() {
		case types.AccessIn, types.AccessOut, types.AccessBoth:
		default:
			return fmt.Errorf("service[%d].direction must be in, out, or both", i)
		}
		if svc.BindIP != "" && net.ParseIP(svc.BindIP) == nil {
			return fmt.Errorf("service[%d].bindIP is not a valid IP", i)
		}
		if len(svc.Ports) == 0 {
			return fmt.Errorf("service[%d].ports is empty", i)
		}
		for _, p := range svc.Ports {
			if p.Start == 0 || p.End == 0 || p.Start > p.End {
				return fmt.Errorf("service[%d] invalid port range %d-%d", i, p.Start, p.End)
			}
		}
	}
	for i, a := range r.Access {
		switch a.Protocol {
		case types.NetworkTCP, types.NetworkUDP, types.TransportQUIC, types.TransportWS:
		default:
			return fmt.Errorf("access[%d].protocol must be tcp, udp, quic, or ws", i)
		}
		if a.Direction != types.AccessIn && a.Direction != types.AccessOut && a.Direction != types.AccessBoth {
			return fmt.Errorf("access[%d].direction must be in, out, or both", i)
		}
		if (a.Direction == types.AccessIn || a.Direction == types.AccessBoth) && len(a.Ports) == 0 {
			return fmt.Errorf("access[%d].ports is empty for inbound access", i)
		}
		if a.BindIP != "" && net.ParseIP(a.BindIP) == nil {
			return fmt.Errorf("access[%d].bindIP is not a valid IP", i)
		}
		if a.Direction == types.AccessOut && a.BindIP != "" {
			return fmt.Errorf("access[%d].bindIP must be empty when direction is out", i)
		}
		for _, p := range a.Ports {
			if p.Start == 0 || p.End == 0 || p.Start > p.End {
				return fmt.Errorf("access[%d] invalid port range %d-%d", i, p.Start, p.End)
			}
		}
	}
	return nil
}

// AllowsInbound 报告其他节点是否可以通过指定协议主动连接本节点。
// 未声明 Access 时保留旧版本的兼容行为。
func (r NodeRegistration) AllowsInbound(protocol string) bool {
	if len(r.Access) == 0 {
		return true
	}
	for _, a := range r.Access {
		if a.Protocol == protocol && (a.Direction == types.AccessIn || a.Direction == types.AccessBoth) {
			return true
		}
	}
	return false
}

// MatchLabels 报告过滤器中的每个键/值是否都存在。
func (r NodeRegistration) MatchLabels(filter map[string]string) bool {
	for k, v := range filter {
		if r.Labels[k] != v {
			return false
		}
	}
	return true
}

// NormalizeScheme 规范化传输方式名称。
func NormalizeScheme(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// ExpandPorts 将端口范围展开为逐个端口，保持声明顺序。
func ExpandPorts(ranges []types.PortRange) []uint16 {
	var out []uint16
	for _, r := range ranges {
		if r.Start == 0 || r.End == 0 || r.Start > r.End {
			continue
		}
		for p := int(r.Start); p <= int(r.End); p++ {
			out = append(out, uint16(p))
		}
	}
	return out
}
