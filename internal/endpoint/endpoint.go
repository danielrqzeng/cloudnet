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
	UDPListenAddr string
	ForwardNode   uint32
	ForwardPort   uint16
	ProxyIngress  string
	Socket        string
	ControlSocket string
	PortRanges    []model.PortRange
}

type lease struct {
	id       string
	ln       net.Listener
	udp      *net.UDPConn
	relay    *net.UDPConn
	dataAddr *net.UDPAddr
	port     uint16
}

// Endpoint is the local access agent. It delivers overlay streams to local
// backends and turns local TCP connections into overlay streams.
type Endpoint struct {
	cfg Config

	mu       sync.Mutex
	ingress  net.Listener
	udp      *net.UDPConn
	leases   map[string]*lease
	active   map[uint16]string
	udpMu    sync.Mutex
	udpConns map[string]*udpSession
}

func New(cfg Config) *Endpoint {
	return &Endpoint{
		cfg: cfg, leases: make(map[string]*lease), active: make(map[uint16]string),
		udpConns: make(map[string]*udpSession),
	}
}

func (e *Endpoint) UDPAddr() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.udp == nil {
		return ""
	}
	return e.udp.LocalAddr().String()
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
	if e.cfg.UDPListenAddr != "" {
		addr, err := net.ResolveUDPAddr("udp", e.cfg.UDPListenAddr)
		if err != nil {
			return fmt.Errorf("endpoint udp: %w", err)
		}
		pc, err := net.ListenUDP("udp", addr)
		if err != nil {
			return fmt.Errorf("endpoint udp: %w", err)
		}
		defer pc.Close()
		e.mu.Lock()
		e.udp = pc
		e.mu.Unlock()
		go e.acceptUDP(ctx, pc)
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
	if req.Scheme == "udp" {
		return s.listenUDP(req)
	}
	if req.Scheme != "tcp" {
		return nil, status.Error(codes.InvalidArgument, "scheme must be tcp or udp")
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

func (s *agentServer) listenUDP(req *pb.ListenRequest) (*pb.ListenResponse, error) {
	port, err := portFromAddr(req.Addr)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if port != 0 && !s.ep.portAllowed(port) {
		return nil, status.Error(codes.InvalidArgument, "port is outside the allowed ranges")
	}
	dataAddr, err := net.ResolveUDPAddr("udp", req.DataSocket)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid data socket")
	}
	pc, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: int(port)})
	if err != nil {
		return nil, status.Error(codes.AlreadyExists, err.Error())
	}
	relay, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		_ = pc.Close()
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	id, err := randomID()
	if err != nil {
		_ = pc.Close()
		_ = relay.Close()
		return nil, status.Error(codes.Internal, err.Error())
	}
	port = uint16(pc.LocalAddr().(*net.UDPAddr).Port)
	s.ep.mu.Lock()
	s.ep.leases[id] = &lease{id: id, udp: pc, relay: relay, dataAddr: dataAddr, port: port}
	s.ep.active[port] = id
	s.ep.mu.Unlock()
	go s.ep.acceptUDPLease(pc, relay, dataAddr, id)
	return &pb.ListenResponse{Addr: pc.LocalAddr().String(), LeaseId: id}, nil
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
		if l.ln != nil {
			_ = l.ln.Close()
		}
		if l.udp != nil {
			_ = l.udp.Close()
		}
		if l.relay != nil {
			_ = l.relay.Close()
		}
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
	if open.Flags&tunnel.FlagUDP != 0 {
		e.deliverUDP(conn, port, open.Session)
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

type udpSession struct {
	mu     sync.Mutex
	client *net.UDPConn
	addr   *net.UDPAddr
	proxy  net.Conn
	id     uint64
	last   time.Time
}

func (s *udpSession) send(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return tunnel.WriteFrame(s.proxy, tunnel.Frame{
		Type: tunnel.TypeDatagram, Session: s.id, Payload: data,
	})
}

func (e *Endpoint) acceptUDP(ctx context.Context, pc *net.UDPConn) {
	go e.cleanupUDP(ctx)
	buf := make([]byte, 65535)
	for {
		n, addr, err := pc.ReadFromUDP(buf)
		if err != nil {
			return
		}
		s := e.udpSession(pc, addr)
		if s == nil {
			continue
		}
		e.udpMu.Lock()
		s.last = time.Now()
		e.udpMu.Unlock()
		_ = s.send(buf[:n])
	}
}

func (e *Endpoint) udpSession(pc *net.UDPConn, addr *net.UDPAddr) *udpSession {
	key := addr.String()
	e.udpMu.Lock()
	defer e.udpMu.Unlock()
	if s := e.udpConns[key]; s != nil {
		return s
	}
	proxy, err := net.Dial("tcp", e.cfg.ProxyIngress)
	if err != nil {
		return nil
	}
	s := &udpSession{
		client: pc, addr: addr, proxy: proxy,
		id: uint64(time.Now().UnixNano()), last: time.Now(),
	}
	if err := tunnel.WriteFrame(proxy, tunnel.Frame{
		Type: tunnel.TypeOpen, Flags: tunnel.FlagUDP, Session: s.id,
		DstNode: e.cfg.ForwardNode, Payload: tunnel.PortPayload(e.cfg.ForwardPort),
	}); err != nil {
		_ = proxy.Close()
		return nil
	}
	e.udpConns[key] = s
	go func() {
		defer e.dropUDPSession(key, s)
		for {
			f, err := tunnel.ReadFrame(s.proxy)
			if err != nil {
				return
			}
			if f.Type == tunnel.TypeDatagram {
				_, _ = s.client.WriteToUDP(f.Payload, s.addr)
			}
			if f.Type == tunnel.TypeRst || f.Type == tunnel.TypeFin {
				return
			}
		}
	}()
	return s
}

func (e *Endpoint) dropUDPSession(key string, s *udpSession) {
	e.udpMu.Lock()
	if e.udpConns[key] == s {
		delete(e.udpConns, key)
	}
	e.udpMu.Unlock()
	_ = s.proxy.Close()
}

func (e *Endpoint) cleanupUDP(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.udpMu.Lock()
			for key, s := range e.udpConns {
				if time.Since(s.last) > 60*time.Second {
					delete(e.udpConns, key)
					_ = s.proxy.Close()
				}
			}
			e.udpMu.Unlock()
		}
	}
}

func encodeUDPPacket(client *net.UDPAddr, payload []byte) []byte {
	ip := client.IP.To4()
	if ip == nil {
		return nil
	}
	buf := make([]byte, 7+len(payload))
	buf[0] = 1
	copy(buf[1:5], ip)
	binary.BigEndian.PutUint16(buf[5:7], uint16(client.Port))
	copy(buf[7:], payload)
	return buf
}

func decodeUDPPacket(b []byte) (*net.UDPAddr, []byte, bool) {
	if len(b) < 7 || b[0] != 1 {
		return nil, nil, false
	}
	addr := &net.UDPAddr{
		IP:   net.IPv4(b[1], b[2], b[3], b[4]),
		Port: int(binary.BigEndian.Uint16(b[5:7])),
	}
	return addr, b[7:], true
}

func (e *Endpoint) acceptUDPLease(pc, relay *net.UDPConn, data *net.UDPAddr, leaseID string) {
	defer e.release(leaseID)
	go func() {
		buf := make([]byte, 65535)
		for {
			n, _, err := relay.ReadFromUDP(buf)
			if err != nil {
				return
			}
			client, payload, ok := decodeUDPPacket(buf[:n])
			if !ok {
				continue
			}
			_, _ = pc.WriteToUDP(payload, client)
		}
	}()
	buf := make([]byte, 65535)
	for {
		n, client, err := pc.ReadFromUDP(buf)
		if err != nil {
			return
		}
		pkt := encodeUDPPacket(client, buf[:n])
		if pkt == nil {
			continue
		}
		_, _ = relay.WriteToUDP(pkt, data)
	}
}

func (e *Endpoint) deliverUDP(conn net.Conn, port uint16, session uint64) {
	udp, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: int(port)})
	if err != nil {
		_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeRst, Session: session})
		return
	}
	defer udp.Close()
	go func() {
		for {
			f, err := tunnel.ReadFrame(conn)
			if err != nil {
				_ = udp.Close()
				return
			}
			switch f.Type {
			case tunnel.TypeDatagram:
				_, _ = udp.Write(f.Payload)
			case tunnel.TypeRst, tunnel.TypeFin:
				_ = udp.Close()
				return
			}
		}
	}()
	buf := make([]byte, 65535)
	for {
		_ = udp.SetReadDeadline(time.Now().Add(60 * time.Second))
		n, err := udp.Read(buf)
		if err != nil {
			return
		}
		if err := tunnel.WriteFrame(conn, tunnel.Frame{
			Type: tunnel.TypeDatagram, Session: session, Payload: buf[:n],
		}); err != nil {
			return
		}
	}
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
