package embed

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// proxyEndpoint is one address where an embed can reach a proxy. The manager
// publishes live proxy registrations; configured ProxyIngress values remain a
// fallback for stand-alone/legacy deployments.
type proxyEndpoint struct {
	ID     uint32
	Scheme string
	Addr   string
}

// liveProxyEndpoints fetches/uses the manager-published proxy list and falls
// back to locally configured ProxyIngress values. It never returns nil when a
// usable candidate exists.
func (n *Node) liveProxyEndpoints(ctx context.Context) []proxyEndpoint {
	var out []proxyEndpoint
	seen := make(map[string]bool)
	add := func(ep proxyEndpoint) {
		if ep.Addr == "" || ep.Scheme == "" {
			return
		}
		key := ep.Scheme + "|" + ep.Addr
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, ep)
	}
	var peers []model.NodeRegistration
	if n.controlClient != nil {
		peers = n.controlClient.Nodes()
		if len(peers) == 0 {
			if err := n.controlClient.RefreshProxyPeers(ctx); err == nil {
				peers = n.controlClient.Nodes()
			}
		}
	}
	for _, p := range peers {
		for _, ep := range proxyEndpointsFromRegistration(p) {
			add(ep)
		}
	}
	fallbackScheme := strings.TrimSpace(n.cfg.ProxyTransport)
	if fallbackScheme == "" {
		fallbackScheme = types.TransportQUIC
	}
	for _, addr := range n.configuredIngresses() {
		add(proxyEndpoint{Scheme: fallbackScheme, Addr: addr})
	}
	return out
}

func (n *Node) configuredIngresses() []string {
	out := make([]string, 0, len(n.cfg.ProxyIngresses)+1)
	seen := make(map[string]bool)
	for _, addr := range append(append([]string(nil), n.cfg.ProxyIngresses...), n.cfg.ProxyIngress) {
		if addr != "" && !seen[addr] {
			seen[addr] = true
			out = append(out, addr)
		}
	}
	return out
}

// proxyEndpointsFromRegistration derives dialable candidates from a proxy's
// advertised Inner addresses and Access declarations.
func proxyEndpointsFromRegistration(p model.NodeRegistration) []proxyEndpoint {
	var out []proxyEndpoint
	seen := make(map[string]bool)
	add := func(scheme, addr string) {
		scheme = strings.TrimSpace(scheme)
		addr = strings.TrimSpace(addr)
		if scheme == "" || addr == "" {
			return
		}
		key := scheme + "|" + addr
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, proxyEndpoint{ID: p.Index, Scheme: scheme, Addr: addr})
	}
	switch strings.TrimSpace(p.Inner.Scheme) {
	case types.TransportWS:
		add(types.TransportWS, p.Inner.WSInternalAddr)
		add(types.TransportWS, p.Inner.WSExternalAddr)
	default:
		add(p.Inner.Scheme, p.Inner.InternalAddr)
		add(p.Inner.Scheme, p.Inner.ExternalAddr)
	}
	host := strings.TrimSpace(p.InternalIP)
	if host == "" {
		host = strings.TrimSpace(p.ExternalIP)
	}
	if host != "" {
		for _, access := range p.Access {
			switch strings.TrimSpace(access.Direction) {
			case "", "in", "both":
			default:
				continue
			}
			protocol := strings.TrimSpace(access.Protocol)
			if protocol != types.TransportTCP && protocol != types.TransportQUIC && protocol != types.TransportWS {
				continue
			}
			if len(access.Ports) == 0 {
				continue
			}
			start := access.Ports[0].Start
			if start == 0 {
				continue
			}
			addr := net.JoinHostPort(host, strconv.Itoa(int(start)))
			add(protocol, addr)
		}
	}
	return out
}

func (n *Node) proxyLinkEndpoints(ctx context.Context) []proxyEndpoint {
	candidates := n.liveProxyEndpoints(ctx)
	wanted := strings.TrimSpace(n.cfg.ProxyTransport)
	if wanted == "" {
		return candidates
	}
	out := make([]proxyEndpoint, 0, len(candidates))
	for _, ep := range candidates {
		if ep.Scheme == wanted {
			out = append(out, ep)
		}
	}
	return out
}

// tcpProxyIngresses returns TCP ingress addresses for Dial/packet/session
// (the legacy ProxyIngress path is always treated as a TCP ingress).
func (n *Node) tcpProxyIngresses(ctx context.Context) []string {
	out := make([]string, 0)
	seen := make(map[string]bool)
	for _, ep := range n.liveProxyEndpoints(ctx) {
		if ep.Scheme != types.TransportTCP {
			continue
		}
		if !seen[ep.Addr] {
			seen[ep.Addr] = true
			out = append(out, ep.Addr)
		}
	}
	// Legacy configured values are TCP endpoints even when ProxyTransport is
	// quic for EdgeLink; keep them as an explicit fallback for direct Dial.
	for _, addr := range n.configuredIngresses() {
		if !seen[addr] {
			seen[addr] = true
			out = append(out, addr)
		}
	}
	return out
}

func (n *Node) dialTCPProxy(ctx context.Context, connect func(net.Conn) (net.Conn, error)) (net.Conn, error) {
	addrs := n.tcpProxyIngresses(ctx)
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no proxy TCP ingress available")
	}
	var lastErr error
	for _, addr := range addrs {
		if ctx.Err() != nil {
			break
		}
		conn, err := n.dialProxy(ctx, addr)
		if err != nil {
			lastErr = err
			continue
		}
		out, err := connect(conn)
		if err != nil {
			_ = conn.Close()
			lastErr = err
			continue
		}
		return out, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no reachable proxy ingress")
	}
	return nil, lastErr
}

func dialEmbedProxy(ctx context.Context, ep proxyEndpoint, tlsConf *tls.Config) (transport.Multiplexed, error) {
	switch ep.Scheme {
	case "", types.TransportQUIC:
		return transport.Dial(ctx, ep.Addr, tlsConf)
	case types.TransportTCP:
		return transport.DialMuxTCP(ctx, ep.Addr, tlsConf)
	case types.TransportWS:
		return transport.DialMuxWS(ctx, ep.Addr, tlsConf)
	default:
		return nil, fmt.Errorf("unsupported embed proxy transport %q", ep.Scheme)
	}
}
