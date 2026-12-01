package endpoint

import (
	"context"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/clock"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// Config contains all endpoint startup options.
type Config struct {
	// ListenAddr is the local TCP ingress address.
	ListenAddr string
	// UDPListenAddr is the local UDP ingress address.
	UDPListenAddr string
	// ForwardNode is the destination node id for accepted connections.
	ForwardNode uint32
	// ForwardPort is the destination service port.
	ForwardPort uint16
	// ProxyIngress is the primary local proxy ingress.
	ProxyIngress string
	// ProxyIngresses are additional first-hop candidates.
	ProxyIngresses []string
	// Socket is the UDS used for overlay delivery.
	Socket string
	// ControlSocket is the local HTTP control socket.
	ControlSocket string
	// PortRanges restricts dynamic listen ports.
	PortRanges []model.PortRange
	// SessionKey is an optional end-to-end PSK.
	SessionKey []byte
	// SessionPrivateKey is the X25519 private key for ECDH sessions.
	SessionPrivateKey []byte
	// SessionSigningKey is the Ed25519 signing key.
	SessionSigningKey []byte
	// EmbedPublicKey is one trusted embed public key.
	EmbedPublicKey []byte
	// EmbedPublicKeys are additional trusted embed public keys.
	EmbedPublicKeys [][]byte
	// KeyBundleURL fetches trusted embed keys from mgr.
	KeyBundleURL string
	// KeyWatchURL streams key revocations from mgr.
	KeyWatchURL string
	// Clock supplies synchronized wall-clock timestamps.
	Clock clock.Clock
}

// lease is one dynamic listener handed to an embed client.
type lease struct {
	// id is the opaque lease id returned to the client.
	id string
	// ln is the TCP listener; nil for a UDP lease.
	ln net.Listener
	// udp is the public UDP socket; nil for a TCP lease.
	udp *net.UDPConn
	// relay is the internal UDP relay socket.
	relay *net.UDPConn
	// dataAddr is the optional packet delivery address.
	dataAddr *net.UDPAddr
	// port is the leased port.
	port uint16
}

// Endpoint is the local access agent. It delivers overlay streams to local
// backends and turns local TCP connections into overlay streams.
type Endpoint struct {
	cfg   Config
	clock clock.Clock

	mu       sync.Mutex
	ingress  net.Listener
	udp      *net.UDPConn
	leases   map[string]*lease
	active   map[uint16]string
	udpMu    sync.Mutex
	udpConns map[string]*udpSession

	deliveryMu sync.Mutex
	deliveries map[uint64]*udpDelivery

	reliableMu sync.Mutex
	reliable   map[uint64]*reliableSession
	ecdhPriv   *ecdh.PrivateKey
	signKey    ed25519.PrivateKey
	embedPubs  []ed25519.PublicKey
	embedIDs   map[[8]byte]bool
	keyMu      sync.Mutex
}

// New creates an endpoint from config, deriving session keys when present.
func New(cfg Config) *Endpoint {
	var ecdhPriv *ecdh.PrivateKey
	if len(cfg.SessionPrivateKey) == 32 {
		if k, err := ecdh.X25519().NewPrivateKey(cfg.SessionPrivateKey); err == nil {
			ecdhPriv = k
		}
	}
	var embedPubs []ed25519.PublicKey
	for _, raw := range append([][]byte{cfg.EmbedPublicKey}, cfg.EmbedPublicKeys...) {
		if len(raw) == ed25519.PublicKeySize {
			embedPubs = append(embedPubs, ed25519.PublicKey(append([]byte(nil), raw...)))
		}
	}
	var signKey ed25519.PrivateKey
	switch len(cfg.SessionSigningKey) {
	case ed25519.SeedSize:
		signKey = ed25519.NewKeyFromSeed(cfg.SessionSigningKey)
	case ed25519.PrivateKeySize:
		signKey = ed25519.PrivateKey(append([]byte(nil), cfg.SessionSigningKey...))
	}
	clk := cfg.Clock
	if clk == nil {
		clk = clock.System{}
	}
	return &Endpoint{
		clock:    clk,
		ecdhPriv: ecdhPriv, signKey: signKey, embedPubs: embedPubs,
		embedIDs: make(map[[8]byte]bool),
		cfg:      cfg, leases: make(map[string]*lease), active: make(map[uint16]string),
		udpConns: make(map[string]*udpSession), deliveries: make(map[uint64]*udpDelivery),
		reliable: make(map[uint64]*reliableSession),
	}
}

func (e *Endpoint) proxyAddrs() []string {
	out := make([]string, 0, len(e.cfg.ProxyIngresses)+1)
	seen := map[string]bool{}
	for _, addr := range append([]string{e.cfg.ProxyIngress}, e.cfg.ProxyIngresses...) {
		if addr != "" && !seen[addr] {
			out = append(out, addr)
			seen[addr] = true
		}
	}
	return out
}

func (e *Endpoint) dialProxy() (net.Conn, error) {
	addrs := e.proxyAddrs()
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no proxy ingress configured")
	}
	if len(addrs) == 1 {
		return net.DialTimeout("tcp", addrs[0], 2*time.Second)
	}
	type result struct {
		conn net.Conn
		dur  time.Duration
		err  error
	}
	results := make(chan result, len(addrs))
	for _, addr := range addrs {
		go func(addr string) {
			start := time.Now()
			conn, err := net.DialTimeout("tcp", addr, 800*time.Millisecond)
			results <- result{conn: conn, dur: time.Since(start), err: err}
		}(addr)
	}
	var best result
	for i := 0; i < len(addrs); i++ {
		res := <-results
		if res.err != nil {
			continue
		}
		if best.conn == nil || res.dur < best.dur {
			if best.conn != nil {
				_ = best.conn.Close()
			}
			best = res
		} else {
			_ = res.conn.Close()
		}
	}
	if best.conn == nil {
		return nil, fmt.Errorf("no reachable proxy ingress")
	}
	return best.conn, nil
}

// SetClock replaces the endpoint wall-clock source.
func (e *Endpoint) SetClock(clk clock.Clock) {
	if clk != nil {
		e.clock = clk
	}
}

// UDPAddr returns the local UDP ingress address.
func (e *Endpoint) UDPAddr() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.udp == nil {
		return ""
	}
	return e.udp.LocalAddr().String()
}

// Addr returns the local TCP ingress address.
func (e *Endpoint) Addr() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ingress == nil {
		return ""
	}
	return e.ingress.Addr().String()
}

// Run starts the endpoint ingress and control loops.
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
		go e.cleanupDeliveries(ctx)
		go e.cleanupReliable(ctx)
		if e.cfg.KeyBundleURL != "" || e.cfg.KeyWatchURL != "" {
			go e.watchKeyBundle(ctx)
		}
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

type listenRequest struct {
	// Scheme is tcp or udp.
	Scheme string `json:"scheme"`
	// Addr is the requested listen address.
	Addr string `json:"addr"`
	// DataSocket is the optional UDS for packet delivery.
	DataSocket string `json:"data_socket"`
	// DataAddr is the optional UDP data address.
	DataAddr string `json:"data_addr"`
}

type listenResponse struct {
	// Addr is the actual bound address.
	Addr string `json:"addr"`
	// LeaseID identifies the lease for release.
	LeaseID string `json:"lease_id"`
}

type releaseRequest struct {
	// LeaseID identifies the lease to release.
	LeaseID string `json:"lease_id"`
}

func (e *Endpoint) serveControl(ctx context.Context) {
	ln, err := net.Listen("unix", e.cfg.ControlSocket)
	if err != nil {
		return
	}
	_ = os.Chmod(e.cfg.ControlSocket, 0o600)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/listen", e.handleListen)
	mux.HandleFunc("POST /v1/release", e.handleRelease)
	mux.HandleFunc("POST /v1/dial", e.handleDial)
	srv := &http.Server{Handler: mux}
	go func() {
		<-ctx.Done()
		_ = srv.Shutdown(context.Background())
		_ = ln.Close()
	}()
	_ = srv.Serve(ln)
}

func writeControlJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (e *Endpoint) handleListen(w http.ResponseWriter, r *http.Request) {
	var req listenRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeControlJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	var (
		addr   string
		id     string
		status int
		err    error
	)
	switch req.Scheme {
	case types.NetworkTCP:
		addr, id, status, err = e.listenTCP(req)
	case types.NetworkUDP:
		addr, id, status, err = e.listenUDP(req)
	default:
		status = http.StatusBadRequest
		err = fmt.Errorf("scheme must be tcp or udp")
	}
	if err != nil {
		if status == 0 {
			status = http.StatusInternalServerError
		}
		writeControlJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeControlJSON(w, http.StatusOK, listenResponse{Addr: addr, LeaseID: id})
}

func (e *Endpoint) listenTCP(req listenRequest) (string, string, int, error) {
	port, err := portFromAddr(req.Addr)
	if err != nil {
		return "", "", http.StatusBadRequest, err
	}
	if port != 0 && !e.portAllowed(port) {
		return "", "", http.StatusBadRequest, fmt.Errorf("port is outside the allowed ranges")
	}
	ln, err := net.Listen("tcp", req.Addr)
	if err != nil {
		return "", "", http.StatusConflict, err
	}
	port = uint16(ln.Addr().(*net.TCPAddr).Port)
	id, err := randomID()
	if err != nil {
		_ = ln.Close()
		return "", "", http.StatusInternalServerError, err
	}
	e.mu.Lock()
	e.leases[id] = &lease{id: id, ln: ln, port: port}
	e.active[port] = id
	e.mu.Unlock()
	go e.acceptLease(ln, req.DataSocket, id)
	return ln.Addr().String(), id, 0, nil
}

func (e *Endpoint) listenUDP(req listenRequest) (string, string, int, error) {
	port, err := portFromAddr(req.Addr)
	if err != nil {
		return "", "", http.StatusBadRequest, err
	}
	if port != 0 && !e.portAllowed(port) {
		return "", "", http.StatusBadRequest, fmt.Errorf("port is outside the allowed ranges")
	}
	dataAddr, err := net.ResolveUDPAddr("udp", req.DataAddr)
	if err != nil {
		return "", "", http.StatusBadRequest, fmt.Errorf("invalid data_addr")
	}
	pc, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: int(port)})
	if err != nil {
		return "", "", http.StatusConflict, err
	}
	relay, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		_ = pc.Close()
		return "", "", http.StatusInternalServerError, err
	}
	id, err := randomID()
	if err != nil {
		_ = pc.Close()
		_ = relay.Close()
		return "", "", http.StatusInternalServerError, err
	}
	port = uint16(pc.LocalAddr().(*net.UDPAddr).Port)
	e.mu.Lock()
	e.leases[id] = &lease{id: id, udp: pc, relay: relay, dataAddr: dataAddr, port: port}
	e.active[port] = id
	e.mu.Unlock()
	go e.acceptUDPLease(pc, relay, dataAddr, id)
	return pc.LocalAddr().String(), id, 0, nil
}

func (e *Endpoint) handleRelease(w http.ResponseWriter, r *http.Request) {
	var req releaseRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeControlJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	e.release(req.LeaseID)
	writeControlJSON(w, http.StatusOK, map[string]string{})
}

func (e *Endpoint) handleDial(w http.ResponseWriter, _ *http.Request) {
	writeControlJSON(w, http.StatusNotImplemented, map[string]string{"error": "use the proxy ingress for Dial"})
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

// ActivePorts returns the currently leased local ports.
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
	if open.Flags&tunnel.FlagSession != 0 {
		e.deliverSession(conn, port, open.Session,
			open.Flags&tunnel.FlagEncrypted != 0, open.Flags&tunnel.FlagECDH != 0,
			open.Flags&tunnel.FlagAuth != 0, open.Flags&tunnel.FlagClientAuth != 0)
		return
	}
	if open.Flags&tunnel.FlagUDP != 0 {
		e.deliverUDP(conn, port, open.Session,
			open.Flags&tunnel.FlagEncrypted != 0, open.Flags&tunnel.FlagECDH != 0,
			open.Flags&tunnel.FlagAuth != 0, open.Flags&tunnel.FlagClientAuth != 0)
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
	// mu serializes sequence allocation and frame writes.
	mu sync.Mutex
	// client is the public UDP socket.
	client *net.UDPConn
	// addr is the client UDP address.
	addr *net.UDPAddr
	// proxy is the ingress-proxy stream.
	proxy net.Conn
	// id is the overlay session id.
	id uint64
	// seq is the next datagram sequence.
	seq uint32
	// last is the last activity time.
	last time.Time
	// clock supplies the packet timestamp.
	clock clock.Clock
}

func (s *udpSession) send(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	return tunnel.WriteFrame(s.proxy, tunnel.Frame{
		Type: tunnel.TypeDatagram, Session: s.id, Seq: s.seq,
		Stream: uint32(s.clock.Now().UnixMilli()), Payload: data,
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
	proxy, err := e.dialProxy()
	if err != nil {
		return nil
	}
	s := &udpSession{
		client: pc, addr: addr, proxy: proxy,
		id: uint64(time.Now().UnixNano()), seq: 1, last: time.Now(), clock: e.clock,
	}
	if err := tunnel.WriteFrame(proxy, tunnel.Frame{
		Type: tunnel.TypeOpen, Flags: tunnel.FlagUDP | tunnel.FlagHopByHop, Session: s.id,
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

type udpDelivery struct {
	// mu protects mutable delivery state and sequence stats.
	mu sync.Mutex
	// done closes when the delivery stops.
	done chan struct{}
	// lastSeen is the last activity time.
	lastSeen time.Time
	// session is the overlay session id.
	session uint64
	// port is the destination service port.
	port uint16
	// backend is the local UDP backend socket.
	backend *net.UDPConn
	// active is the current ingress-proxy stream.
	active net.Conn
	// seen tracks recently received sequence numbers for dedup/reorder stats.
	seen map[uint32]time.Time
	// outSeq is the next downstream sequence.
	outSeq uint32
	// clock supplies packet timestamps and jitter arrival times.
	clock clock.Clock
	// aead decrypts upstream datagrams when encryption is enabled.
	aead cipher.AEAD
	// ecdhPriv and signKey authenticate this endpoint.
	ecdhPriv *ecdh.PrivateKey
	signKey  ed25519.PrivateKey
	// embedKeys are trusted embed signing keys.
	embedKeys []ed25519.PublicKey
	// endpointPub is the endpoint public key sent to clients.
	endpointPub []byte
	// requireClient requires a client signature.
	requireClient bool

	// Upstream sequence tracking and jitter stats.
	upInit       bool
	upBase       uint32
	upHighest    uint32
	upReceived   uint64
	upLost       uint64
	upReordered  uint64
	upLastTS     int64
	upLastArrive int64
	upJitter     float64
}

func (d *udpDelivery) handshake(payload []byte) ([]byte, bool) {
	if len(payload) < 32 {
		return nil, false
	}
	pub := payload[:32]
	var clientSig []byte
	if len(payload) > 32 {
		clientSig = payload[32:]
	}
	d.mu.Lock()
	priv := d.ecdhPriv
	embedKeys := d.embedKeys
	requireClient := d.requireClient
	endpointPub := d.endpointPub
	signKey := d.signKey
	session := d.session
	d.mu.Unlock()
	if priv == nil {
		return nil, false
	}
	if requireClient && !tunnel.VerifySessionClientAuthPayload(embedKeys, session, pub, endpointPub, clientSig) {
		return nil, false
	}
	peer, err := ecdh.X25519().NewPublicKey(pub)
	if err != nil {
		return nil, false
	}
	shared, err := priv.ECDH(peer)
	if err != nil {
		return nil, false
	}
	key, err := tunnel.DeriveSessionKey(shared, session)
	if err != nil {
		return nil, false
	}
	aead, err := tunnel.NewAEAD(key)
	if err != nil {
		return nil, false
	}
	var ack []byte
	if len(signKey) > 0 {
		ack = tunnel.SignSessionAuthAck(signKey, session, pub, endpointPub)
	}
	d.mu.Lock()
	d.aead = aead
	d.mu.Unlock()
	return ack, true
}

func (d *udpDelivery) start(e *Endpoint, session uint64) {
	go func() {
		buf := make([]byte, 65535)
		for {
			_ = d.backend.SetReadDeadline(time.Now().Add(60 * time.Second))
			n, err := d.backend.Read(buf)
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					continue
				}
				return
			}
			d.mu.Lock()
			active := d.active
			seq := d.outSeq
			d.outSeq++
			aead := d.aead
			d.mu.Unlock()
			if active == nil {
				continue
			}
			payload := buf[:n]
			if aead != nil {
				payload = tunnel.SealSession(aead, session, 1, seq, payload)
			}
			_ = tunnel.WriteFrame(active, tunnel.Frame{
				Type: tunnel.TypeDatagram, Session: session, Seq: seq,
				Stream: uint32(d.clock.Now().UnixMilli()), Payload: payload,
			})
		}
	}()
}

func (d *udpDelivery) attach(conn net.Conn) {
	d.mu.Lock()
	d.active = conn
	d.mu.Unlock()
}

func (d *udpDelivery) detach(conn net.Conn) {
	d.mu.Lock()
	if d.active == conn {
		d.active = nil
	}
	d.mu.Unlock()
}

func (d *udpDelivery) observe(seq uint32, sendMS int64) {
	now := d.clock.Now().UnixMilli()
	if !d.upInit {
		d.upInit = true
		d.upBase, d.upHighest = seq, seq
		d.upReceived = 1
	} else {
		d.upReceived++
		if seq < d.upHighest {
			d.upReordered++
		} else {
			d.upHighest = seq
		}
	}
	expected := uint64(d.upHighest-d.upBase) + 1
	if expected > d.upReceived {
		d.upLost = expected - d.upReceived
	}
	if sendMS != 0 && d.upLastTS != 0 {
		transit := now - sendMS
		prev := d.upLastArrive - d.upLastTS
		diff := transit - prev
		if diff < 0 {
			diff = -diff
		}
		d.upJitter += (float64(diff) - d.upJitter) / 16
	}
	d.upLastTS, d.upLastArrive = sendMS, now
}

func (d *udpDelivery) startStats(session uint64) {
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-d.done:
				return
			case <-ticker.C:
			}
			d.mu.Lock()
			active := d.active
			stats := tunnel.DatagramStats{
				Received: d.upReceived, Lost: d.upLost,
				Reordered: d.upReordered, JitterMS: d.upJitter,
			}
			d.mu.Unlock()
			if active == nil {
				continue
			}
			_ = tunnel.WriteFrame(active, tunnel.Frame{
				Type: tunnel.TypeDatagramStats, Session: session,
				Payload: tunnel.EncodeDatagramStats(stats),
			})
		}
	}()
}

func (d *udpDelivery) handle(conn net.Conn, f tunnel.Frame) {
	d.mu.Lock()
	d.lastSeen = time.Now()
	aead := d.aead
	d.mu.Unlock()
	payload := f.Payload
	if aead != nil {
		plain, err := tunnel.OpenSession(aead, d.session, 0, f.Seq, f.Payload)
		if err != nil {
			return
		}
		payload = plain
	}
	if f.Seq != 0 {
		d.mu.Lock()
		if d.seen == nil {
			d.seen = make(map[uint32]time.Time)
		}
		if _, ok := d.seen[f.Seq]; ok {
			d.mu.Unlock()
			return
		}
		if len(d.seen) > 4096 {
			d.seen = make(map[uint32]time.Time)
		}
		d.seen[f.Seq] = time.Now()
		d.active = conn
		d.observe(f.Seq, int64(f.Stream))
		d.mu.Unlock()
	} else {
		d.attach(conn)
	}
	_, _ = d.backend.Write(payload)
}

func (e *Endpoint) cleanupDeliveries(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.deliveryMu.Lock()
			for id, d := range e.deliveries {
				d.mu.Lock()
				idle := time.Since(d.lastSeen)
				d.mu.Unlock()
				if idle > 60*time.Second {
					delete(e.deliveries, id)
					close(d.done)
					_ = d.backend.Close()
				}
			}
			e.deliveryMu.Unlock()
		}
	}
}

func (e *Endpoint) delivery(session uint64, port uint16, encrypted, useECDH, requireAuth, clientAuth bool) *udpDelivery {
	e.deliveryMu.Lock()
	defer e.deliveryMu.Unlock()
	if d := e.deliveries[session]; d != nil {
		return d
	}
	e.keyMu.Lock()
	embedPubs := append([]ed25519.PublicKey(nil), e.embedPubs...)
	e.keyMu.Unlock()
	var aead cipher.AEAD
	if useECDH {
		if e.ecdhPriv == nil {
			return nil
		}
		if requireAuth && len(e.signKey) == 0 {
			return nil
		}
		if (clientAuth || len(embedPubs) > 0) && len(embedPubs) == 0 {
			return nil
		}
		encrypted = true
	} else if encrypted {
		if len(e.cfg.SessionKey) == 0 {
			return nil
		}
		a, err := tunnel.NewAEAD(e.cfg.SessionKey)
		if err != nil {
			return nil
		}
		aead = a
	}
	backend, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: int(port)})
	if err != nil {
		return nil
	}
	var endpointPub []byte
	if e.ecdhPriv != nil {
		endpointPub = e.ecdhPriv.PublicKey().Bytes()
	}
	d := &udpDelivery{
		session: session, port: port, backend: backend, outSeq: 1, seen: make(map[uint32]time.Time),
		done: make(chan struct{}), lastSeen: time.Now(), clock: e.clock, aead: aead,
		ecdhPriv: e.ecdhPriv, signKey: e.signKey, embedKeys: embedPubs,
		endpointPub: endpointPub, requireClient: clientAuth || len(embedPubs) > 0,
	}
	e.deliveries[session] = d
	d.start(e, session)
	d.startStats(session)
	return d
}

func (e *Endpoint) deliverUDP(conn net.Conn, port uint16, session uint64, encrypted, useECDH, requireAuth, clientAuth bool) {
	d := e.delivery(session, port, encrypted, useECDH, requireAuth, clientAuth)
	if d == nil {
		_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeRst, Session: session})
		return
	}
	if useECDH {
		f, err := tunnel.ReadFrame(conn)
		if err != nil || f.Type != tunnel.TypeKeyExchange {
			_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeRst, Session: session})
			return
		}
		sig, ok := d.handshake(f.Payload)
		if !ok {
			_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeRst, Session: session})
			return
		}
		if sig != nil {
			_ = tunnel.WriteFrame(conn, tunnel.Frame{
				Type: tunnel.TypeKeyExchangeAck, Session: session, Payload: sig,
			})
		}
	}
	d.attach(conn)
	defer d.detach(conn)
	for {
		f, err := tunnel.ReadFrame(conn)
		if err != nil {
			return
		}
		switch f.Type {
		case tunnel.TypeDatagram:
			d.handle(conn, f)
		case tunnel.TypeKeyExchange:
			sig, ok := d.handshake(f.Payload)
			if !ok {
				return
			}
			if sig != nil {
				_ = tunnel.WriteFrame(conn, tunnel.Frame{
					Type: tunnel.TypeKeyExchangeAck, Session: session, Payload: sig,
				})
			}
		case tunnel.TypePing:
			_ = tunnel.WriteFrame(conn, tunnel.Frame{
				Type: tunnel.TypePong, Session: session, Payload: f.Payload,
			})
		case tunnel.TypeRst, tunnel.TypeFin:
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
	proxy, err := e.dialProxy()
	if err != nil {
		return
	}
	defer proxy.Close()
	open := tunnel.Frame{
		Type:    tunnel.TypeOpen,
		Flags:   tunnel.FlagHopByHop,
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
