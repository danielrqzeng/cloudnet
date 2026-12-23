package types

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// PortRange 是一个闭区间 [Start, End]，用于 externalTraffic/internalTraffic。
type PortRange struct {
	// Start 是区间起始端口。
	Start uint16 `json:"start" yaml:"start"`
	// End 是区间结束端口。
	End uint16 `json:"end" yaml:"end"`
}

// ServiceCapability 声明 网关的网外网络能力，对应 cloudnet.externalTraffic。
// 它既描述入站监听能力，也描述出站本地源端口能力；Mode 区分纯能力声明
// 与可承接 LISTEN 的实际网关能力。
type ServiceCapability struct {
	// ID 是能力在同一个网关 内的稳定标识，lease/CONNECT/日志都引用它。
	ID string `json:"id" yaml:"id"`
	// Protocol 是 tcp、udp 或 http。
	Protocol string `json:"protocol" yaml:"protocol"`
	// Direction 是 in、out 或 both。
	Direction string `json:"direction" yaml:"direction"`
	// BindIP 是本地绑定地址：in 是监听地址，out 是出口源地址；
	// 该字段只用于本机，不上报到控制面。
	BindIP string `json:"-" yaml:"bindIP"`
	// Ports 在 in 方向是监听端口，在 out 方向是本地源端口范围。
	Ports []PortRange `json:"ports" yaml:"ports"`
	// Mode 是 capability（仅声明，可被其他 embed 使用）或 listen（可
	// 承接 LISTEN 并实际绑定）。省略时按 listen 处理以兼容旧配置。
	Mode string `json:"mode,omitempty" yaml:"mode,omitempty"`
}

const (
	// ServiceModeCapability 只声明网外能力，不启动网关监听器。
	ServiceModeCapability = "capability"
	// ServiceModeListen 允许 embed 通过 LISTEN 租约绑定该能力。
	ServiceModeListen = "listen"
)

// EffectiveDirection 返回能力的有效方向；旧配置未写 direction 时按 in 处理。
func (s ServiceCapability) EffectiveDirection() string {
	if s.Direction == "" {
		return AccessIn
	}
	return s.Direction
}

// EffectiveMode 返回能力的有效模式；未填写时默认 listen。
func (s ServiceCapability) EffectiveMode() string {
	if s.Mode == "" {
		return ServiceModeListen
	}
	return s.Mode
}

// ValidServiceMode 检查 externalTraffic 的模式值。
func ValidServiceMode(mode string) bool {
	return mode == "" || mode == ServiceModeCapability || mode == ServiceModeListen
}

// ValidCapabilityID 检查 externalTraffic 的 id 是否合法。
func ValidCapabilityID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i, r := range id {
		ok := r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
		if i > 0 {
			ok = ok || r == '-' || r == '_' || r == '.'
		}
		if !ok {
			return false
		}
	}
	return true
}

// AccessCapability 声明其他节点可以怎样联系本节点，对应 cloudnet.internalTraffic。
type AccessCapability struct {
	// Protocol 是 tcp、quic 或 ws；udp 仅用于业务会话声明，不是网中监听器。
	Protocol string `json:"protocol" yaml:"protocol"`
	// Direction 是 in、out 或 both：in 表示允许其他节点连入，
	// out 表示本节点可以主动连出，both 表示两种方向都允许。
	Direction string `json:"direction" yaml:"direction"`
	// BindIP 是 in/both 方向监听器绑定的本机地址；out 方向不监听，
	// 因此留空。该字段只用于本机监听，不上报到控制面。
	BindIP string `json:"-" yaml:"bindIP"`
	// Ports 是该访问方式允许的端口范围。
	Ports []PortRange `json:"ports" yaml:"ports"`
}

// EgressPolicy 是 网关出口目标的白名单/黑名单。
// 规则形式为 IP、CIDR、IP:port 或 CIDR:port；deny 优先，空 allow 表示不限制。
type EgressPolicy struct {
	// Allow 是允许的目标；为空表示不启用白名单。
	Allow []string `json:"allow,omitempty" yaml:"allow"`
	// Deny 是拒绝的目标；优先于 Allow。
	Deny []string `json:"deny,omitempty" yaml:"deny"`
}

// Validate 检查每条规则是否可解析。
func (p EgressPolicy) Validate() error {
	for _, rule := range append(append([]string(nil), p.Allow...), p.Deny...) {
		if _, _, err := parseEgressRule(rule); err != nil {
			return err
		}
	}
	return nil
}

// Allows 判断目标是否被策略允许。
func (p EgressPolicy) Allows(ip net.IP, port int) bool {
	for _, rule := range p.Deny {
		if egressRuleMatches(rule, ip, port) {
			return false
		}
	}
	if len(p.Allow) == 0 {
		return true
	}
	for _, rule := range p.Allow {
		if egressRuleMatches(rule, ip, port) {
			return true
		}
	}
	return false
}

func egressRuleMatches(rule string, ip net.IP, port int) bool {
	network, rulePort, err := parseEgressRule(rule)
	if err != nil {
		return false
	}
	if rulePort != 0 && rulePort != port {
		return false
	}
	if network.IP != nil {
		return network.Contains(ip)
	}
	return network.IP.Equal(ip)
}

func parseEgressRule(rule string) (*net.IPNet, int, error) {
	rule = strings.TrimSpace(rule)
	if rule == "" {
		return nil, 0, fmt.Errorf("empty egress rule")
	}
	host, portStr, err := net.SplitHostPort(rule)
	port := 0
	if err == nil {
		p, convErr := strconv.Atoi(portStr)
		if convErr != nil || p < 1 || p > 65535 {
			return nil, 0, fmt.Errorf("invalid egress port %q", portStr)
		}
		port = p
		rule = host
	} else {
		// CIDR:port 不能直接 SplitHostPort；只在 CIDR 形式下拆最后一个冒号。
		// 裸 IPv6 地址不能这样拆，否则会把最后一段误当端口。
		rule = strings.Trim(rule, "[]")
		if strings.Contains(rule, "/") {
			if i := strings.LastIndex(rule, ":"); i > 0 {
				if p, convErr := strconv.Atoi(rule[i+1:]); convErr == nil && p >= 1 && p <= 65535 {
					port = p
					rule = rule[:i]
				}
			}
		}
	}
	if strings.Contains(rule, "/") {
		_, network, err := net.ParseCIDR(rule)
		if err != nil {
			return nil, 0, fmt.Errorf("invalid egress CIDR %q: %w", rule, err)
		}
		return network, port, nil
	}
	ip := net.ParseIP(rule)
	if ip == nil {
		return nil, 0, fmt.Errorf("invalid egress IP %q", rule)
	}
	return &net.IPNet{IP: ip, Mask: net.CIDRMask(len(ip)*8, len(ip)*8)}, port, nil
}
