package embed

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/yourorg/cloudnet/internal/tunnel"
)

// Config points the SDK at a local proxy ingress.
type Config struct {
	NodeID       uint32
	ProxyIngress string
}

// Node is a minimal M0 embed client. It can open overlay streams to a node
// and a port; Listen is deferred to M1 (port leases).
type Node struct {
	cfg Config
}

func New(cfg Config) (*Node, error) {
	if cfg.ProxyIngress == "" {
		return nil, fmt.Errorf("proxy ingress is required")
	}
	return &Node{cfg: cfg}, nil
}

func (n *Node) Dial(ctx context.Context, nodeID uint32, port uint16) (net.Conn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", n.cfg.ProxyIngress)
	if err != nil {
		return nil, err
	}
	open := tunnel.Frame{
		Type:    tunnel.TypeOpen,
		Session: uint64(time.Now().UnixNano()),
		DstNode: nodeID,
		Payload: tunnel.PortPayload(port),
	}
	if err := tunnel.WriteFrame(conn, open); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func (n *Node) Close() error { return nil }
