package embed

import (
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	crand "crypto/rand"
	"fmt"
	"io"
	"math/rand"
	"net"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/keybundle"
	"github.com/danielrqzeng/cloudnet/internal/session"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

// DialSession opens a reliable sequenced byte stream over all reachable proxy
// ingresses. Chunks are sent on every path; any ACK releases the chunk.
func (n *Node) DialSession(ctx context.Context, nodeID uint32, port uint16, ingresses []string) (net.Conn, error) {
	if len(ingresses) == 0 {
		return nil, fmt.Errorf("no proxy ingress")
	}
	id := uint64(time.Now().UnixNano())
	s := &sessionConn{
		ctx: ctx, nodeID: nodeID, port: port, ingresses: ingresses,
		id:      id,
		sendSeq: 1, recvNext: 1, maxUnacked: 4 << 20,
		totalCWND: 128 << 10, totalSsthresh: 512 << 10,
		sendBuf: make(map[uint32][]byte), sentOn: make(map[uint32]*sessionPath),
		retransmitAt: make(map[uint32]time.Time), recvBuf: make(map[uint32][]byte),
		sentAt: make(map[uint32]time.Time), rto: 500 * time.Millisecond,
		opened: make(map[int]bool), sink: n.cfg.SessionSink,
		done: make(chan struct{}), finAck: make(chan struct{}), keyBundleURL: n.cfg.KeyBundleURL, keyWatchURL: n.cfg.KeyWatchURL,
	}
	s.cond = sync.NewCond(&s.mu)
	if len(n.cfg.EndpointPublicKey) > 0 {
		priv, err := ecdh.X25519().GenerateKey(crand.Reader)
		if err != nil {
			return nil, err
		}
		peer, err := ecdh.X25519().NewPublicKey(n.cfg.EndpointPublicKey)
		if err != nil {
			return nil, err
		}
		shared, err := priv.ECDH(peer)
		if err != nil {
			return nil, err
		}
		key, err := tunnel.DeriveSessionKey(shared, id)
		if err != nil {
			return nil, err
		}
		aead, err := tunnel.NewAEAD(key)
		if err != nil {
			return nil, err
		}
		s.aead, s.encrypted, s.ecdh = aead, true, true
		s.embedPub = priv.PublicKey().Bytes()
		s.keyExchange = append([]byte(nil), s.embedPub...)
		s.endpointPub = n.cfg.EndpointPublicKey
		if len(n.cfg.EmbedSigningKey) > 0 {
			var signKey ed25519.PrivateKey
			switch len(n.cfg.EmbedSigningKey) {
			case ed25519.SeedSize:
				signKey = ed25519.NewKeyFromSeed(n.cfg.EmbedSigningKey)
			case ed25519.PrivateKeySize:
				signKey = ed25519.PrivateKey(append([]byte(nil), n.cfg.EmbedSigningKey...))
			default:
				return nil, fmt.Errorf("embed signing key must be 32/64 bytes")
			}
			auth := tunnel.SignSessionClientAuthPayload(signKey, id, s.embedPub, s.endpointPub)
			s.keyExchange = append(s.keyExchange, auth...)
			s.clientAuth = true
		}
		for _, raw := range append([][]byte{n.cfg.EndpointSigningKey}, n.cfg.EndpointSigningKeys...) {
			if len(raw) == 0 {
				continue
			}
			if len(raw) != ed25519.PublicKeySize {
				return nil, fmt.Errorf("endpoint signing key must be 32 bytes")
			}
			s.signingKeys = append(s.signingKeys, ed25519.PublicKey(append([]byte(nil), raw...)))
		}
		if n.cfg.KeyBundleURL != "" {
			if keys, err := keybundle.Fetch(ctx, n.cfg.KeyBundleURL); err == nil {
				s.signingKeys = append(s.signingKeys, keys...)
			}
		}
		if len(s.signingKeys) > 0 {
			s.authRequired = true
		}
	} else if len(n.cfg.SessionKey) > 0 {
		aead, err := tunnel.NewAEAD(n.cfg.SessionKey)
		if err != nil {
			return nil, err
		}
		s.aead, s.encrypted = aead, true
	}
	s.mu.Lock()
	err := s.openLocked()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	go s.heartbeat()
	go s.reportLoop()
	go s.retransmitLoop()
	if n.cfg.KeyBundleURL != "" || n.cfg.KeyWatchURL != "" {
		watchCtx, cancel := context.WithCancel(context.Background())
		s.watchCtx, s.watchCancel = watchCtx, cancel
		go s.keyWatchLoop()
	}
	return s, nil
}

// PathStat is one per-path transport sample for an embed session.
type PathStat struct {
	Addr        string
	RTT         time.Duration
	Primary     bool
	Sent        uint64
	Retransmits uint64
	Failures    uint64
	InFlight    uint64
	BWKBps      float64
	CWND        uint64
	CoupledCWND uint64
	RTO         time.Duration
}

type sessionPath struct {
	conn        net.Conn
	addr        string
	idx         int
	lastSeen    time.Time
	lastPing    time.Time
	rtt         time.Duration
	rttSet      bool
	sent        uint64
	retransmits uint64
	failures    uint64
	inFlight    uint64
	acked       uint64
	lastAcked   uint64
	lastBW      time.Time
	bwKBps      float64
	srtt        time.Duration
	rttvar      time.Duration
	rto         time.Duration
	cwnd        uint64
	ssthresh    uint64
}

type sessionConn struct {
	ctx       context.Context
	nodeID    uint32
	port      uint16
	ingresses []string
	id        uint64

	mu            sync.Mutex
	cond          *sync.Cond
	paths         []*sessionPath
	primary       *sessionPath
	opened        map[int]bool
	sendSeq       uint32
	recvNext      uint32
	sendBuf       map[uint32][]byte
	sentOn        map[uint32]*sessionPath
	retransmitAt  map[uint32]time.Time
	sentAt        map[uint32]time.Time
	rto           time.Duration
	recvBuf       map[uint32][]byte
	readBuf       bytes.Buffer
	closed        bool
	writeClosed   bool
	readEOF       bool
	unacked       int
	maxUnacked    int
	totalCWND     uint64
	totalSsthresh uint64
	totalInFlight uint64
	switches      uint64
	retired       []session.PathStat
	sink          session.Sink
	done          chan struct{}
	doneOnce      sync.Once
	finAck        chan struct{}
	finOnce       sync.Once
	aead          cipher.AEAD
	encrypted     bool
	ecdh          bool
	keyExchange   []byte
	embedPub      []byte
	endpointPub   []byte
	clientAuth    bool
	signingKeys   []ed25519.PublicKey
	authRequired  bool
	keyVerified   bool
	keyErr        error
	endpointKeyID [8]byte
	keyBundleURL  string
	keyWatchURL   string
	watchCtx      context.Context
	watchCancel   context.CancelFunc
}

func (s *sessionConn) openLocked() error {
	for i := 0; i < len(s.ingresses); i++ {
		if s.opened[i] {
			continue
		}
		s.opened[i] = true
		addr := s.ingresses[i]
		var d net.Dialer
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		conn, err := d.DialContext(ctx, "tcp", addr)
		cancel()
		if err != nil {
			continue
		}
		flags := tunnel.FlagSession
		if s.encrypted {
			flags |= tunnel.FlagEncrypted
		}
		if s.ecdh {
			flags |= tunnel.FlagECDH
		}
		if s.authRequired {
			flags |= tunnel.FlagAuth
		}
		if s.clientAuth {
			flags |= tunnel.FlagClientAuth
		}
		open := tunnel.Frame{
			Type: tunnel.TypeOpen, Flags: flags,
			Session: s.id, DstNode: s.nodeID,
			Payload: tunnel.PortPayload(s.port),
		}
		if err := tunnel.WriteFrame(conn, open); err != nil {
			_ = conn.Close()
			continue
		}
		if s.keyExchange != nil {
			if err := tunnel.WriteFrame(conn, tunnel.Frame{
				Type: tunnel.TypeKeyExchange, Session: s.id, Payload: s.keyExchange,
			}); err != nil {
				_ = conn.Close()
				continue
			}
		}
		path := &sessionPath{
			conn: conn, addr: addr, idx: i, lastSeen: time.Now(),
			rto: 500 * time.Millisecond, cwnd: 64 << 10, ssthresh: 256 << 10,
		}
		s.paths = append(s.paths, path)
		go s.readLoop(path)
	}
	if len(s.paths) == 0 {
		return fmt.Errorf("no reachable proxy ingress")
	}
	s.selectLocked()
	return nil
}

func (s *sessionConn) readLoop(path *sessionPath) {
	for {
		f, err := tunnel.ReadFrame(path.conn)
		if err != nil {
			s.dropPath(path)
			return
		}
		s.mu.Lock()
		path.lastSeen = time.Now()
		s.mu.Unlock()
		switch f.Type {
		case tunnel.TypeData:
			s.onData(path.conn, f)
		case tunnel.TypeAck:
			s.onAck(f.Seq)
		case tunnel.TypeSack:
			s.onSack(f.Seq, f.Payload)
		case tunnel.TypePong:
			s.mu.Lock()
			if !path.lastPing.IsZero() {
				rtt := time.Since(path.lastPing)
				if path.rttSet {
					path.rtt = (path.rtt*3 + rtt) / 4
				} else {
					path.rtt, path.rttSet = rtt, true
				}
				path.lastPing = time.Time{}
				if path.srtt == 0 {
					path.srtt = rtt
					path.rttvar = rtt / 2
				} else {
					diff := path.srtt - rtt
					if diff < 0 {
						diff = -diff
					}
					path.rttvar = (3*path.rttvar + diff) / 4
					path.srtt = (7*path.srtt + rtt) / 8
				}
				path.rto = path.srtt + 4*path.rttvar
				if path.rto < 200*time.Millisecond {
					path.rto = 200 * time.Millisecond
				}
				if path.rto > 2*time.Second {
					path.rto = 2 * time.Second
				}
				if path == s.primary {
					s.rto = path.rto
				}
			}
			s.maybeSelectLocked()
			s.mu.Unlock()
		case tunnel.TypeKeyExchangeAck:
			s.mu.Lock()
			if len(s.signingKeys) > 0 {
				if !tunnel.VerifySessionAuthAck(s.signingKeys, s.id, s.embedPub, s.endpointPub, f.Payload) {
					s.keyErr = fmt.Errorf("endpoint key exchange signature invalid")
				} else {
					s.keyVerified = true
					if len(f.Payload) >= 8 {
						copy(s.endpointKeyID[:], f.Payload[:8])
					}
				}
			}
			s.cond.Broadcast()
			s.mu.Unlock()
		case tunnel.TypeFinAck:
			s.finOnce.Do(func() { close(s.finAck) })
		case tunnel.TypeFin:
			s.mu.Lock()
			s.readEOF = true
			s.cond.Broadcast()
			s.mu.Unlock()
			_ = tunnel.WriteFrame(path.conn, tunnel.Frame{Type: tunnel.TypeFinAck, Session: s.id})
		case tunnel.TypeRst:
			s.dropPath(path)
			return
		}
	}
}

func (s *sessionConn) dropPath(path *sessionPath) {
	s.mu.Lock()
	found := false
	for i, p := range s.paths {
		if p == path {
			s.paths = append(s.paths[:i], s.paths[i+1:]...)
			found = true
			break
		}
	}
	if !found || s.closed {
		s.mu.Unlock()
		return
	}
	_ = path.conn.Close()
	if s.primary == path {
		s.primary = nil
	}
	if len(s.paths) == 0 {
		if err := s.openLocked(); err != nil {
			s.closed = true
			s.doneOnce.Do(func() { close(s.done) })
			s.cond.Broadcast()
		}
	}
	if s.primary == nil {
		s.selectLocked()
	} else {
		s.resendLocked()
	}
	s.mu.Unlock()
	go s.emitPaths()
}

func (s *sessionConn) resendLocked() {
	if s.primary == nil {
		return
	}
	for seq, payload := range s.sendBuf {
		wire := s.encode(seq, payload)
		if old := s.sentOn[seq]; old != nil && old != s.primary {
			if old.inFlight >= uint64(len(payload)) {
				old.inFlight -= uint64(len(payload))
			} else {
				old.inFlight = 0
			}
			s.primary.inFlight += uint64(len(payload))
			s.sentOn[seq] = s.primary
		} else if old == nil {
			s.primary.inFlight += uint64(len(payload))
			s.sentOn[seq] = s.primary
		}
		s.primary.retransmits++
		_ = tunnel.WriteFrame(s.primary.conn, tunnel.Frame{
			Type: tunnel.TypeData, Session: s.id, Seq: seq, Payload: wire,
		})
	}
}

func (s *sessionConn) selectLocked() {
	if len(s.paths) == 0 {
		s.primary = nil
		return
	}
	best := s.paths[0]
	for _, p := range s.paths[1:] {
		if p.rttSet && (!best.rttSet || p.rtt < best.rtt) {
			best = p
		}
	}
	if s.primary == best {
		return
	}
	s.primary = best
	s.switches++
	_ = tunnel.WriteFrame(best.conn, tunnel.Frame{Type: tunnel.TypeSelect, Session: s.id})
	s.resendLocked()
	go s.emitPaths()
}

func (s *sessionConn) reportLoop() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			s.emitPaths()
		}
	}
}

func (s *sessionConn) emitPaths() {
	if s.sink == nil {
		return
	}
	s.mu.Lock()
	stats := make([]session.PathStat, 0, len(s.paths)+len(s.retired))
	stats = append(stats, s.retired...)
	for _, p := range s.paths {
		stats = append(stats, s.pathStatLocked(p))
	}
	s.mu.Unlock()
	if len(stats) > 0 {
		s.sink.Write(session.Batch{Paths: stats})
	}
}

func (s *sessionConn) pathStatLocked(p *sessionPath) session.PathStat {
	return session.PathStat{
		NodeID: s.nodeID, Session: s.id, Addr: p.addr,
		RTTms: float64(p.rtt.Microseconds()) / 1000, Primary: p == s.primary,
		Switches: s.switches, Sent: p.sent, Retransmits: p.retransmits,
		Failures: p.failures, InFlight: p.inFlight, BWKBps: p.bwKBps,
		CWND: p.cwnd, CoupledCWND: s.totalCWND,
		RTOms:   float64(p.rto.Microseconds()) / 1000,
		Updated: time.Now(),
	}
}

func (s *sessionConn) pickPathLocked(size int) *sessionPath {
	const maxPerPath = 1 << 20
	if s.totalCWND == 0 {
		s.totalCWND = 128 << 10
		s.totalSsthresh = 512 << 10
	}
	if s.totalInFlight+uint64(size) > s.totalCWND {
		return nil
	}
	var candidates []*sessionPath
	for _, p := range s.paths {
		limit := p.cwnd
		if limit == 0 {
			limit = 64 << 10
		}
		if limit > maxPerPath {
			limit = maxPerPath
		}
		if p.inFlight+uint64(size) <= limit {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	if len(candidates) == 1 {
		return candidates[0]
	}
	total := 0.0
	weights := make([]float64, len(candidates))
	for i, p := range candidates {
		w := 1.0
		if p.bwKBps > 0 {
			w = p.bwKBps
		} else if p.rttSet && p.rtt > 0 {
			w = float64(10*time.Millisecond) / float64(p.rtt+time.Millisecond)
		}
		if w < 0.05 {
			w = 0.05
		}
		weights[i] = w
		total += w
	}
	r := rand.Float64() * total
	for i, w := range weights {
		if r < w {
			return candidates[i]
		}
		r -= w
	}
	return candidates[len(candidates)-1]
}

func (s *sessionConn) maybeSelectLocked() {
	if len(s.paths) == 0 {
		s.primary = nil
		return
	}
	best := s.paths[0]
	for _, p := range s.paths[1:] {
		if p.rttSet && (!best.rttSet || p.rtt < best.rtt) {
			best = p
		}
	}
	if s.primary == nil || s.primary == best {
		if s.primary == nil {
			s.selectLocked()
		}
		return
	}
	if !s.primary.rttSet || best.rttSet && best.rtt*5 < s.primary.rtt*4 {
		s.selectLocked()
	}
}

func (s *sessionConn) heartbeat() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for range ticker.C {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		paths := append([]*sessionPath(nil), s.paths...)
		s.mu.Unlock()
		for _, path := range paths {
			s.mu.Lock()
			stale := time.Since(path.lastSeen) > 3*time.Second
			path.lastPing = time.Now()
			s.mu.Unlock()
			if stale {
				s.dropPath(path)
				continue
			}
			_ = tunnel.WriteFrame(path.conn, tunnel.Frame{
				Type: tunnel.TypePing, Session: s.id,
				Payload: []byte(time.Now().Format(time.RFC3339Nano)),
			})
		}
	}
}

func (s *sessionConn) onData(conn net.Conn, f tunnel.Frame) {
	s.mu.Lock()
	payload := f.Payload
	if s.aead != nil {
		plain, err := tunnel.OpenSession(s.aead, s.id, 1, f.Seq, f.Payload)
		if err != nil {
			s.mu.Unlock()
			return
		}
		payload = plain
	}
	if f.Seq < s.recvNext {
		s.mu.Unlock()
		return
	}
	if f.Seq == s.recvNext {
		s.readBuf.Write(payload)
		s.recvNext++
		for {
			next, ok := s.recvBuf[s.recvNext]
			if !ok {
				break
			}
			delete(s.recvBuf, s.recvNext)
			s.readBuf.Write(next)
			s.recvNext++
		}
	} else {
		s.recvBuf[f.Seq] = append([]byte(nil), payload...)
	}
	ack := s.recvNext - 1
	s.cond.Broadcast()
	s.mu.Unlock()
	_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeAck, Session: s.id, Seq: ack})
}

func (s *sessionConn) encode(seq uint32, plaintext []byte) []byte {
	if s.aead == nil {
		return plaintext
	}
	return tunnel.SealSession(s.aead, s.id, 0, seq, plaintext)
}

func (s *sessionConn) releaseLocked(seq uint32, payload []byte, now time.Time) {
	if path := s.sentOn[seq]; path != nil {
		if path.inFlight >= uint64(len(payload)) {
			path.inFlight -= uint64(len(payload))
		} else {
			path.inFlight = 0
		}
		path.acked += uint64(len(payload))
		if path.cwnd == 0 {
			path.cwnd = 64 << 10
		}
		if path.cwnd < path.ssthresh {
			path.cwnd += uint64(len(payload))
		} else if path.cwnd > 0 {
			path.cwnd += 1460 * uint64(len(payload)) / path.cwnd
		}
		if path.cwnd > 1<<20 {
			path.cwnd = 1 << 20
		}
		if path.lastBW.IsZero() {
			path.lastBW, path.lastAcked = now, path.acked
		} else if elapsed := now.Sub(path.lastBW); elapsed >= time.Second {
			path.bwKBps = float64(path.acked-path.lastAcked) / 1024 / elapsed.Seconds()
			path.lastBW, path.lastAcked = now, path.acked
		}
	}
	if s.totalInFlight >= uint64(len(payload)) {
		s.totalInFlight -= uint64(len(payload))
	} else {
		s.totalInFlight = 0
	}
	if s.totalCWND == 0 {
		s.totalCWND = 128 << 10
	}
	if s.totalCWND < s.totalSsthresh {
		s.totalCWND += uint64(len(payload))
	} else {
		s.totalCWND += 1460 * uint64(len(payload)) / s.totalCWND
	}
	if s.totalCWND > 4<<20 {
		s.totalCWND = 4 << 20
	}
	delete(s.sentOn, seq)
	delete(s.retransmitAt, seq)
	delete(s.sentAt, seq)
	s.unacked -= len(payload)
	delete(s.sendBuf, seq)
}

func (s *sessionConn) onAck(ack uint32) {
	now := time.Now()
	s.mu.Lock()
	for seq, payload := range s.sendBuf {
		if seq <= ack {
			s.releaseLocked(seq, payload, now)
		}
	}
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *sessionConn) onSack(ack uint32, payload []byte) {
	ranges := tunnel.DecodeSACK(payload)
	if len(ranges) == 0 {
		return
	}
	now := time.Now()
	s.mu.Lock()
	count := 0
	maxEnd := ack
	for _, r := range ranges {
		if r.End > maxEnd {
			maxEnd = r.End
		}
		for seq := r.Start; seq <= r.End && seq > ack && count < 4096; seq++ {
			if p, ok := s.sendBuf[seq]; ok {
				s.releaseLocked(seq, p, now)
				count++
			}
			if seq == ^uint32(0) {
				break
			}
		}
	}
	// Fast retransmit holes between cumulative ACK and highest SACKed seq.
	for seq := ack + 1; seq <= maxEnd && seq > ack; seq++ {
		if _, ok := s.sendBuf[seq]; !ok {
			continue
		}
		if last, ok := s.retransmitAt[seq]; ok && now.Sub(last) < 200*time.Millisecond {
			continue
		}
		s.retransmitAt[seq] = now
		s.fastRetransmitLocked(seq)
		if seq == ^uint32(0) {
			break
		}
	}
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *sessionConn) fastRetransmitLocked(seq uint32) {
	payload, ok := s.sendBuf[seq]
	if !ok {
		return
	}
	s.retransmitLocked(seq, payload, time.Now())
}

func (s *sessionConn) retransmitLocked(seq uint32, payload []byte, now time.Time) {
	path := s.pickPathLocked(len(payload))
	if path == nil {
		path = s.primary
	}
	if path == nil {
		return
	}
	if old := s.sentOn[seq]; old != nil && old != path {
		if old.inFlight >= uint64(len(payload)) {
			old.inFlight -= uint64(len(payload))
		} else {
			old.inFlight = 0
		}
	}
	if s.sentOn[seq] != path {
		path.inFlight += uint64(len(payload))
		s.sentOn[seq] = path
	}
	if path.cwnd > 0 {
		path.cwnd /= 2
		if path.cwnd < 32<<10 {
			path.cwnd = 32 << 10
		}
		path.ssthresh = path.cwnd
	}
	if s.totalCWND > 0 {
		s.totalCWND /= 2
		if s.totalCWND < 64<<10 {
			s.totalCWND = 64 << 10
		}
		s.totalSsthresh = s.totalCWND
	}
	path.retransmits++
	s.retransmitAt[seq] = now
	wire := s.encode(seq, payload)
	_ = tunnel.WriteFrame(path.conn, tunnel.Frame{
		Type: tunnel.TypeData, Session: s.id, Seq: seq, Payload: wire,
	})
}

func (s *sessionConn) keyWatchLoop() {
	if s.keyWatchURL != "" {
		for {
			_ = keybundle.Watch(s.watchCtx, s.keyWatchURL, s.checkEndpointKeys)
			if s.watchCtx.Err() != nil {
				return
			}
			time.Sleep(2 * time.Second)
		}
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			keys, err := keybundle.FetchWithIDs(context.Background(), s.keyBundleURL)
			if err != nil {
				continue
			}
			s.checkEndpointKeys(keys)
		}
	}
}

func (s *sessionConn) checkEndpointKeys(keys []keybundle.Key) {
	s.mu.Lock()
	if !s.keyVerified {
		s.mu.Unlock()
		return
	}
	id := s.endpointKeyID
	s.mu.Unlock()
	for _, key := range keys {
		if key.ID == id {
			return
		}
	}
	_ = s.Close()
}

func (s *sessionConn) retransmitLoop() {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			s.retransmitOnce()
		}
	}
}

func (s *sessionConn) retransmitOnce() {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	for seq, payload := range s.sendBuf {
		last := s.sentAt[seq]
		if r, ok := s.retransmitAt[seq]; ok {
			last = r
		}
		rto := s.rto
		if path := s.sentOn[seq]; path != nil && path.rto > 0 {
			rto = path.rto
		}
		if last.IsZero() || now.Sub(last) < rto {
			continue
		}
		s.retransmitLocked(seq, payload, now)
	}
}

// Write sends bytes over the reliable overlay session.
func (s *sessionConn) Write(b []byte) (int, error) {
	done := 0
	for done < len(b) {
		n := len(b) - done
		if n > 32*1024 {
			n = 32 * 1024
		}
		s.mu.Lock()
		if s.closed || s.writeClosed {
			s.mu.Unlock()
			return done, fmt.Errorf("closed")
		}
		deadline := time.Now().Add(5 * time.Second)
		for s.authRequired && !s.keyVerified && s.keyErr == nil && !s.closed {
			if time.Now().After(deadline) {
				s.mu.Unlock()
				return done, fmt.Errorf("key exchange timeout")
			}
			timer := time.AfterFunc(100*time.Millisecond, s.cond.Broadcast)
			s.cond.Wait()
			timer.Stop()
		}
		if s.keyErr != nil {
			err := s.keyErr
			s.mu.Unlock()
			return done, err
		}
		if len(s.paths) == 0 {
			if err := s.openLocked(); err != nil {
				s.mu.Unlock()
				return done, err
			}
		}
		seq := s.sendSeq
		s.sendSeq++
		payload := append([]byte(nil), b[done:done+n]...)
		s.sendBuf[seq] = payload
		s.unacked += len(payload)
		var path *sessionPath
		for {
			if s.closed {
				s.mu.Unlock()
				return done, fmt.Errorf("closed")
			}
			path = s.pickPathLocked(n)
			if path != nil {
				break
			}
			s.cond.Wait()
		}
		path.sent++
		path.inFlight += uint64(n)
		s.totalInFlight += uint64(n)
		s.sentOn[seq] = path
		s.sentAt[seq] = time.Now()
		wire := s.encode(seq, payload)
		s.mu.Unlock()

		if err := tunnel.WriteFrame(path.conn, tunnel.Frame{
			Type: tunnel.TypeData, Session: s.id, Seq: seq, Payload: wire,
		}); err != nil {
			s.dropPath(path)
			s.mu.Lock()
			if s.primary == nil {
				s.mu.Unlock()
				return done, fmt.Errorf("write failed on all paths")
			}
			s.resendLocked()
			s.mu.Unlock()
		}

		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return done + n, fmt.Errorf("closed")
		}
		for s.unacked > s.maxUnacked && !s.closed {
			s.cond.Wait()
		}
		s.mu.Unlock()
		done += n
	}
	return len(b), nil
}

// Read receives bytes from the reliable overlay session.
func (s *sessionConn) Read(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.readBuf.Len() == 0 {
		if s.readEOF {
			return 0, io.EOF
		}
		if s.closed {
			return 0, fmt.Errorf("closed")
		}
		s.cond.Wait()
	}
	return s.readBuf.Read(b)
}

// CloseWrite half-closes the sending side and waits for FIN-ACK.
func (s *sessionConn) CloseWrite() error {
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		if s.closed || s.writeClosed || s.unacked == 0 {
			s.mu.Unlock()
			break
		}
		remaining := time.Until(deadline)
		s.mu.Unlock()
		if remaining <= 0 {
			break
		}
		timer := time.AfterFunc(remaining, s.cond.Broadcast)
		s.mu.Lock()
		s.cond.Wait()
		s.mu.Unlock()
		timer.Stop()
	}
	s.mu.Lock()
	if s.closed || s.writeClosed {
		s.mu.Unlock()
		return nil
	}
	s.writeClosed = true
	primary := s.primary
	seq := s.sendSeq - 1
	s.mu.Unlock()
	if primary != nil {
		_ = tunnel.WriteFrame(primary.conn, tunnel.Frame{
			Type: tunnel.TypeHalfFin, Session: s.id, Seq: seq,
		})
	}
	return nil
}

// Close closes the session and its proxy connection.
func (s *sessionConn) Close() error {
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		if s.closed || s.unacked == 0 {
			s.mu.Unlock()
			break
		}
		remaining := time.Until(deadline)
		s.mu.Unlock()
		if remaining <= 0 {
			break
		}
		timer := time.AfterFunc(remaining, s.cond.Broadcast)
		s.mu.Lock()
		s.cond.Wait()
		s.mu.Unlock()
		timer.Stop()
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	primary := s.primary
	seq := s.sendSeq - 1
	s.mu.Unlock()

	if primary != nil {
		_ = tunnel.WriteFrame(primary.conn, tunnel.Frame{
			Type: tunnel.TypeFin, Session: s.id, Seq: seq,
		})
	}
	select {
	case <-s.finAck:
	case <-time.After(2 * time.Second):
	}

	s.mu.Lock()
	s.closed = true
	s.writeClosed = true
	if s.watchCancel != nil {
		s.watchCancel()
	}
	s.doneOnce.Do(func() { close(s.done) })
	s.cond.Broadcast()
	paths := append([]*sessionPath(nil), s.paths...)
	s.paths = nil
	s.mu.Unlock()
	for _, p := range paths {
		_ = p.conn.Close()
	}
	return nil
}

// PathStats returns current per-path transport samples.
func (s *sessionConn) PathStats() []PathStat {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]PathStat, 0, len(s.paths))
	for _, p := range s.paths {
		out = append(out, PathStat{
			Addr: p.addr, RTT: p.rtt, Primary: p == s.primary,
			Sent: p.sent, Retransmits: p.retransmits, Failures: p.failures,
			InFlight: p.inFlight, BWKBps: p.bwKBps,
			CWND: p.cwnd, CoupledCWND: s.totalCWND, RTO: p.rto,
		})
	}
	return out
}

// LocalAddr reports a synthetic session address.
func (s *sessionConn) LocalAddr() net.Addr { return packetAddr(fmt.Sprintf("session-%d", s.id)) }

// RemoteAddr reports the destination node and port.
func (s *sessionConn) RemoteAddr() net.Addr {
	return packetAddr(fmt.Sprintf("node-%d:%d", s.nodeID, s.port))
}

// SetDeadline is a no-op; deadlines are handled internally.
func (s *sessionConn) SetDeadline(time.Time) error { return nil }

// SetReadDeadline is a no-op.
func (s *sessionConn) SetReadDeadline(time.Time) error { return nil }

// SetWriteDeadline is a no-op.
func (s *sessionConn) SetWriteDeadline(time.Time) error { return nil }
