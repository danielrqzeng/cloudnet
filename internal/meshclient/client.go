// Package meshclient maintains an optional EdgeLink from the manager into the
// CloudNet mesh. The link carries wake-up hints only: nodes still synchronize
// their authoritative state through short HTTP polling.
package meshclient

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/topology"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// ErrNoLink means the optional manager-to-mesh link is currently unavailable.
var ErrNoLink = errors.New("meshclient: no active link")

// Config describes how the manager reaches the proxy ingress.
type Config struct {
	Addr        string
	Transport   string // "", quic, tcp, ws
	TLS         *tls.Config
	NodeID      uint32
	DialTimeout time.Duration
	RetryMin    time.Duration
	RetryMax    time.Duration
}

// Client is a best-effort sender of TypeNodeNotice frames.
type Client struct {
	cfg Config

	mu   sync.Mutex
	link transport.Multiplexed
}

// New creates a mesh notice client.
func New(cfg Config) *Client {
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = 5 * time.Second
	}
	if cfg.RetryMin <= 0 {
		cfg.RetryMin = 2 * time.Second
	}
	if cfg.RetryMax <= 0 {
		cfg.RetryMax = 30 * time.Second
	}
	return &Client{cfg: cfg}
}

// Run maintains the optional link until ctx is cancelled. Connection failures
// are retried with bounded backoff and never block the manager.
func (c *Client) Run(ctx context.Context) {
	backoff := c.cfg.RetryMin
	for {
		if ctx.Err() != nil {
			return
		}
		link, err := c.connect(ctx)
		if err != nil {
			if !sleep(ctx, backoff) {
				return
			}
			backoff *= 2
			if backoff > c.cfg.RetryMax {
				backoff = c.cfg.RetryMax
			}
			continue
		}
		backoff = c.cfg.RetryMin
		c.mu.Lock()
		c.link = link
		c.mu.Unlock()
		err = c.readLoop(ctx, link)
		c.mu.Lock()
		if c.link == link {
			c.link = nil
		}
		c.mu.Unlock()
		_ = link.Close()
		if ctx.Err() != nil {
			return
		}
		if !sleep(ctx, c.cfg.RetryMin) {
			return
		}
	}
}

func (c *Client) connect(ctx context.Context) (transport.Multiplexed, error) {
	if c.cfg.Addr == "" || c.cfg.TLS == nil {
		return nil, fmt.Errorf("meshclient: address and TLS config are required")
	}
	dctx, cancel := context.WithTimeout(ctx, c.cfg.DialTimeout)
	defer cancel()
	var link transport.Multiplexed
	var err error
	switch c.cfg.Transport {
	case "", types.TransportQUIC:
		link, err = transport.Dial(dctx, c.cfg.Addr, c.cfg.TLS)
	case types.TransportTCP:
		link, err = transport.DialMuxTCP(dctx, c.cfg.Addr, c.cfg.TLS)
	case types.TransportWS:
		link, err = transport.DialMuxWS(dctx, c.cfg.Addr, c.cfg.TLS)
	default:
		return nil, fmt.Errorf("meshclient: unsupported transport %q", c.cfg.Transport)
	}
	if err != nil {
		return nil, err
	}
	stream, err := link.Open(dctx)
	if err != nil {
		_ = link.Close()
		return nil, err
	}
	if err := tunnel.WriteFrame(stream, tunnel.Frame{
		Type:    tunnel.TypeHello,
		SrcNode: c.cfg.NodeID,
		Payload: []byte(types.NodeTypeMgr),
	}); err != nil {
		_ = stream.Close()
		_ = link.Close()
		return nil, err
	}
	ack, err := tunnel.ReadFrame(stream)
	_ = stream.Close()
	if err != nil || ack.Type != tunnel.TypeHelloAck {
		_ = link.Close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("meshclient: unexpected hello reply type %d", ack.Type)
	}
	return link, nil
}

func (c *Client) readLoop(ctx context.Context, link transport.Multiplexed) error {
	for {
		stream, err := link.AcceptStream(ctx)
		if err != nil {
			return err
		}
		go c.handleStream(stream)
	}
}

func (c *Client) handleStream(stream transport.Stream) {
	defer stream.Close()
	f, err := tunnel.ReadFrame(stream)
	if err != nil {
		return
	}
	if f.Type == tunnel.TypePing {
		_ = tunnel.WriteFrame(stream, tunnel.Frame{Type: tunnel.TypePong, SrcNode: c.cfg.NodeID, Session: f.Session})
	}
}

// Notice sends one hint for target. It returns ErrNoLink immediately when the
// optional manager link is down; callers intentionally ignore that error.
func (c *Client) Notice(target uint32, reason string) error {
	if target == 0 {
		return nil
	}
	c.mu.Lock()
	link := c.link
	c.mu.Unlock()
	if link == nil {
		return ErrNoLink
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	stream, err := link.Open(ctx)
	if err != nil {
		return err
	}
	defer stream.Close()
	payload, err := json.Marshal(map[string]string{"reason": reason})
	if err != nil {
		return err
	}
	return tunnel.WriteFrame(stream, tunnel.Frame{
		Type:    tunnel.TypeNodeNotice,
		SrcNode: c.cfg.NodeID,
		DstNode: target,
		Flags:   tunnel.FlagHopByHop,
		TTL:     topology.MaxHops,
		Payload: payload,
	})
}

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
