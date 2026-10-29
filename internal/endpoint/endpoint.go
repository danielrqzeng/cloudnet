package endpoint

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/yourorg/cloudnet/internal/tunnel"
	pb "github.com/yourorg/cloudnet/pkg/cloudnetpb/cloudnet/v1"
)

type Config struct {
	ListenAddr    string
	ForwardNode   uint32
	ForwardPort   uint16
	ProxyIngress  string
	Socket        string
	ControlSocket string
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
	if e.cfg.ControlSocket != "" {
		go e.serveControl(ctx)
	}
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

type agentServer struct {
	pb.UnimplementedAgentServer
	ep *Endpoint
}

func (s *agentServer) Listen(_ context.Context, req *pb.ListenRequest) (*pb.ListenResponse, error) {
	if req.Scheme != "tcp" {
		return nil, status.Error(codes.InvalidArgument, "only tcp is supported in M1")
	}
	ln, err := net.Listen("tcp", req.Addr)
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	go s.ep.acceptLease(ln, req.DataSocket)
	return &pb.ListenResponse{Addr: ln.Addr().String()}, nil
}

func (s *agentServer) Dial(context.Context, *pb.DialRequest) (*pb.DialResponse, error) {
	return nil, status.Error(codes.Unimplemented, "use the proxy ingress for Dial in M1")
}

func (e *Endpoint) serveControl(ctx context.Context) {
	ln, err := net.Listen("unix", e.cfg.ControlSocket)
	if err != nil {
		return
	}
	srv := grpc.NewServer()
	pb.RegisterAgentServer(srv, &agentServer{ep: e})
	go func() {
		<-ctx.Done()
		srv.Stop()
		_ = ln.Close()
	}()
	_ = srv.Serve(ln)
}

func (e *Endpoint) acceptLease(ln net.Listener, dataSocket string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			data, err := net.Dial("unix", dataSocket)
			if err != nil {
				return
			}
			defer data.Close()
			var id [4]byte
			binary.BigEndian.PutUint32(id[:], uint32(time.Now().UnixNano()))
			if _, err := data.Write(id[:]); err != nil {
				return
			}
			bridge(c, data)
		}()
	}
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
