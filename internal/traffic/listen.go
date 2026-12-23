// Package traffic 把 cloudnet.internalTraffic 中的访问声明展开为
// 本机实际监听的地址。externalTraffic 只是能力声明，不在这里绑定端口。
package traffic

import (
	"fmt"
	"net"
	"strconv"

	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// Listener 是一个已经展开到具体端口的网中监听地址。
type Listener struct {
	// Protocol 是 tcp、quic 或 ws。
	Protocol string
	// Addr 是 host:port 形式的本机绑定地址。
	Addr string
	// Port 是展开后的端口。
	Port uint16
}

// Listeners 只展开 in/both 方向的网中流量声明。
// out 方向不监听，bindIP 必须为空。
func Listeners(access []types.AccessCapability) ([]Listener, error) {
	used := make(map[string]string)
	var out []Listener
	for i, a := range access {
		source := fmt.Sprintf("internalTraffic[%d]", i)
		if a.Direction == types.AccessOut {
			if a.BindIP != "" {
				return nil, fmt.Errorf("%s bindIP must be empty when direction is out", source)
			}
			continue
		}
		if a.Direction != types.AccessIn && a.Direction != types.AccessBoth {
			return nil, fmt.Errorf("%s direction must be in, out, or both", source)
		}
		bind := a.BindIP
		if bind == "" {
			bind = "0.0.0.0"
		}
		if net.ParseIP(bind) == nil {
			return nil, fmt.Errorf("%s bindIP is not a valid IP", source)
		}
		var network string
		switch a.Protocol {
		case types.NetworkTCP:
			network = types.NetworkTCP
		case types.TransportQUIC:
			network = types.TransportQUIC
		case types.TransportWS:
			network = types.TransportWS
		case types.NetworkUDP:
			return nil, fmt.Errorf("%s: internal UDP listener is not implemented", source)
		default:
			return nil, fmt.Errorf("%s protocol must be tcp, quic, or ws", source)
		}
		if len(a.Ports) == 0 {
			return nil, fmt.Errorf("%s ports is empty", source)
		}
		for _, port := range model.ExpandPorts(a.Ports) {
			key := fmt.Sprintf("%s/%d", network, port)
			if prev, ok := used[key]; ok {
				return nil, fmt.Errorf("%s and %s both require %s port %d", prev, source, network, port)
			}
			used[key] = source
			out = append(out, Listener{
				Protocol: network,
				Addr:     net.JoinHostPort(bind, strconv.Itoa(int(port))),
				Port:     port,
			})
		}
	}
	return out, nil
}

// Protocols 返回 in/both 声明里出现的协议，去重并保持配置顺序。
func Protocols(access []types.AccessCapability) []string {
	seen := make(map[string]bool)
	var out []string
	for _, a := range access {
		if a.Direction == types.AccessOut {
			continue
		}
		if !seen[a.Protocol] {
			seen[a.Protocol] = true
			out = append(out, a.Protocol)
		}
	}
	return out
}

// First 返回指定协议的第一个监听地址。
func First(listeners []Listener, protocol string) (Listener, bool) {
	for _, l := range listeners {
		if l.Protocol == protocol {
			return l, true
		}
	}
	return Listener{}, false
}
