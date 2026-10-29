package endpoint

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/yourorg/cloudnet/internal/tunnel"
)

type Config struct {
	ListenAddr   string
	ForwardNode  uint32
	ForwardPort  uint16
	ProxyIngress string
	Socket       string
}

// Endpoint is the local access agent. It delivers overlay streams to local
// backends and turns local TCP connections into overlay streams.
type Endpoint struct {
	cfg Config

	mu      sync.Mutex
	ingress net.Listener
}

func New(cfg Config) *Endpoint { return &Endpoint{cfg: cfg} }

func (e *Endpoint) Addr() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ingress == nil {
		return ""
	}
	return e.ingress.Addr().String()
}

func (e *Endpoint) Run(ctx context.Context) error {
	if e.cfg.Socket != "" {
		ln, err := net.Listen("unix", e.cfg.Socket)
		if err != nil {
			return fmt.Errorf("endpoint socket: %w", err)
		}
		defer ln.Close()
		go e.acceptDelivery(ctx, ln)
	}
	if e.cfg.ListenAddr != "" {
		ln, err := net.Listen("tcp", e.cfg.ListenAddr)
		if err != nil {
			return fmt.Errorf("endpoint listen: %w", err)
		}
		defer ln.Close()
		e.mu.Lock()
		e.ingress = ln
		e.mu.Unlock()
		go e.acceptIngress(ctx, ln)
	}
	<-ctx.Done()
	return ctx.Err()
}

func (e *Endpoint) acceptDelivery(_ context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go e.deliver(conn)
	}
}

func (e *Endpoint) deliver(conn net.Conn) {
	defer conn.Close()
	open, err := tunnel.ReadFrame(conn)
	if err != nil {
		return
	}
	port, err := tunnel.ParsePort(open.Payload)
	if err != nil {
		return
	}
	backend, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 5*time.Second)
	if err != nil {
		_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeRst, Session: open.Session})
		return
	}
	defer backend.Close()
	bridge(conn, backend)
}

func (e *Endpoint) acceptIngress(_ context.Context, ln net.Listener) {
	for {
		client, err := ln.Accept()
		if err != nil {
			return
		}
		go e.forward(client)
	}
}

func (e *Endpoint) forward(client net.Conn) {
	defer client.Close()
	proxy, err := net.Dial("tcp", e.cfg.ProxyIngress)
	if err != nil {
		return
	}
	defer proxy.Close()
	open := tunnel.Frame{
		Type:    tunnel.TypeOpen,
		Session: uint64(time.Now().UnixNano()),
		DstNode: e.cfg.ForwardNode,
		Payload: tunnel.PortPayload(e.cfg.ForwardPort),
	}
	if err := tunnel.WriteFrame(proxy, open); err != nil {
		return
	}
	bridge(client, proxy)
}

func bridge(a, b io.ReadWriteCloser) {
	go func() {
		_, _ = io.Copy(a, b)
		_ = a.Close()
		_ = b.Close()
	}()
	_, _ = io.Copy(b, a)
	_ = a.Close()
	_ = b.Close()
}
