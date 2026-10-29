package endpoint

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/yourorg/cloudnet/internal/model"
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
	PortRanges    []model.PortRange
}

type lease struct {
	id   string
	ln   net.Listener
	port uint16
}

// Endpoint is the local access agent. It delivers overlay streams to local
// backends and turns local TCP connections into overlay streams.
type Endpoint struct {
	cfg Config

	mu      sync.Mutex
	ingress net.Listener
	leases  map[string]*lease
	active  map[uint16]string
}

func New(cfg Config) *Endpoint {
	return &Endpoint{cfg: cfg, leases: make(map[string]*lease), active: make(map[uint16]string)}
}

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
	port, err := portFromAddr(req.Addr)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if port != 0 && !s.ep.portAllowed(port) {
		return nil, status.Error(codes.InvalidArgument, "port is outside the allowed ranges")
	}
	ln, err := net.Listen("tcp", req.Addr)
	if err != nil {
		return nil, status.Error(codes.AlreadyExists, err.Error())
	}
	port = uint16(ln.Addr().(*net.TCPAddr).Port)
	id, err := randomID()
	if err != nil {
		_ = ln.Close()
		return nil, status.Error(codes.Internal, err.Error())
	}
	s.ep.mu.Lock()
	s.ep.leases[id] = &lease{id: id, ln: ln, port: port}
	s.ep.active[port] = id
	s.ep.mu.Unlock()
	go s.ep.acceptLease(ln, req.DataSocket, id)
	return &pb.ListenResponse{Addr: ln.Addr().String(), LeaseId: id}, nil
}

func (s *agentServer) Release(_ context.Context, req *pb.ReleaseRequest) (*pb.ReleaseResponse, error) {
	s.ep.release(req.LeaseId)
	return &pb.ReleaseResponse{}, nil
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

func (e *Endpoint) acceptLease(ln net.Listener, dataSocket, leaseID string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			e.release(leaseID)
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

func (e *Endpoint) release(id string) {
	e.mu.Lock()
	l, ok := e.leases[id]
	if ok {
		delete(e.leases, id)
		delete(e.active, l.port)
	}
	e.mu.Unlock()
	if ok {
		_ = l.ln.Close()
	}
}

func (e *Endpoint) ActivePorts() []uint16 {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]uint16, 0, len(e.active))
	for p := range e.active {
		out = append(out, p)
	}
	return out
}

func (e *Endpoint) portAllowed(port uint16) bool {
	if len(e.cfg.PortRanges) == 0 {
		return true
	}
	for _, r := range e.cfg.PortRanges {
		if port >= r.Start && port <= r.End {
			return true
		}
	}
	return false
}

func portFromAddr(addr string) (uint16, error) {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, err
	}
	var n int
	if _, err := fmt.Sscanf(p, "%d", &n); err != nil || n < 0 || n > 65535 {
		return 0, fmt.Errorf("invalid port %q", p)
	}
	return uint16(n), nil
}

func randomID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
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
