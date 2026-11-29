package endpoint

import (
	"context"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"fmt"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/keybundle"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

type reliableSession struct {
	mu            sync.Mutex
	cond          *sync.Cond
	id            uint64
	backend       net.Conn
	aead          cipher.AEAD
	encrypted     bool
	ecdh          bool
	ecdhPriv      *ecdh.PrivateKey
	signKey       ed25519.PrivateKey
	embedKeys     []ed25519.PublicKey
	embedKeyID    [8]byte
	clientAuthed  bool
	requireClient bool
	endpointPub   []byte
	conns         map[net.Conn]bool
	sendConn      net.Conn
	recvNext      uint32
	recvBuf       map[uint32][]byte
	sendNext      uint32
	sendBuf       map[uint32][]byte
	unacked       int
	maxUnacked    int
	lastSeen      time.Time
	closed        bool
}

func (e *Endpoint) deliverSession(conn net.Conn, port uint16, session uint64, encrypted, useECDH, requireAuth, clientAuth bool) {
	s := e.session(session, port, encrypted, useECDH, requireAuth, clientAuth)
	if s == nil {
		_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeRst, Session: session})
		return
	}
	s.attach(conn)
	defer s.detach(conn)
	for {
		f, err := tunnel.ReadFrame(conn)
		if err != nil {
			return
		}
		switch f.Type {
		case tunnel.TypeData:
			s.onData(conn, f)
		case tunnel.TypeAck:
			s.onAck(f.Seq)
		case tunnel.TypeSelect:
			s.selectConn(conn)
		case tunnel.TypePing:
			_ = tunnel.WriteFrame(conn, tunnel.Frame{
				Type: tunnel.TypePong, Session: session, Payload: f.Payload,
			})
		case tunnel.TypeKeyExchange:
			sig, ok := s.onKeyExchange(f.Payload)
			if !ok {
				_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeRst, Session: session})
				return
			}
			if sig != nil {
				_ = tunnel.WriteFrame(conn, tunnel.Frame{
					Type: tunnel.TypeKeyExchangeAck, Session: session, Payload: sig,
				})
			}
		case tunnel.TypeHalfFin:
			s.halfClose()
		case tunnel.TypeFin:
			_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeFinAck, Session: session})
			e.removeSession(session)
			s.close()
			return
		case tunnel.TypeRst:
			return
		}
	}
}

func (e *Endpoint) session(id uint64, port uint16, encrypted, useECDH, requireAuth, clientAuth bool) *reliableSession {
	if e.cfg.KeyBundleURL != "" {
		e.refreshEmbedKeys()
	}
	e.keyMu.Lock()
	embedPubs := append([]ed25519.PublicKey(nil), e.embedPubs...)
	e.keyMu.Unlock()
	e.reliableMu.Lock()
	defer e.reliableMu.Unlock()
	if s := e.reliable[id]; s != nil {
		return s
	}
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
	backend, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 5*time.Second)
	if err != nil {
		return nil
	}
	var endpointPub []byte
	if e.ecdhPriv != nil {
		endpointPub = e.ecdhPriv.PublicKey().Bytes()
	}
	s := &reliableSession{
		id: id, backend: backend, aead: aead, encrypted: encrypted,
		ecdh: useECDH, ecdhPriv: e.ecdhPriv, signKey: e.signKey,
		embedKeys: embedPubs, requireClient: clientAuth || len(embedPubs) > 0,
		endpointPub: endpointPub,
		recvNext:    1, sendNext: 1,
		recvBuf: make(map[uint32][]byte), sendBuf: make(map[uint32][]byte),
		maxUnacked: 4 << 20, lastSeen: time.Now(), conns: make(map[net.Conn]bool),
	}
	s.cond = sync.NewCond(&s.mu)
	e.reliable[id] = s
	go s.readBackend(id, e)
	return s
}

func (e *Endpoint) removeSession(id uint64) {
	e.reliableMu.Lock()
	delete(e.reliable, id)
	e.reliableMu.Unlock()
}

func (s *reliableSession) attach(conn net.Conn) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.conns[conn] = true
	if s.sendConn == nil {
		s.sendConn = conn
	}
	s.lastSeen = time.Now()
	next := s.recvNext
	seqs := make([]uint32, 0, len(s.sendBuf))
	for seq := range s.sendBuf {
		seqs = append(seqs, seq)
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	payloads := make([][]byte, len(seqs))
	for i, seq := range seqs {
		payloads[i] = s.encode(seq, s.sendBuf[seq])
	}
	s.mu.Unlock()
	_ = tunnel.WriteFrame(conn, tunnel.Frame{
		Type: tunnel.TypeAck, Session: s.id, Seq: next - 1,
	})
	for i, seq := range seqs {
		_ = tunnel.WriteFrame(conn, tunnel.Frame{
			Type: tunnel.TypeData, Session: s.id, Seq: seq, Payload: payloads[i],
		})
	}
	s.mu.Lock()
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (e *Endpoint) refreshEmbedKeys() {
	keys, err := keybundle.FetchWithIDs(context.Background(), e.cfg.KeyBundleURL)
	if err != nil {
		return
	}
	e.applyEmbedKeys(keys)
}

func (e *Endpoint) applyEmbedKeys(keys []keybundle.Key) {
	pubs := make([]ed25519.PublicKey, 0, len(keys))
	ids := make(map[[8]byte]bool, len(keys))
	for _, key := range keys {
		pubs = append(pubs, key.Public)
		ids[key.ID] = true
	}
	e.keyMu.Lock()
	e.embedPubs, e.embedIDs = pubs, ids
	e.keyMu.Unlock()
	e.dropRevokedEmbedSessions(ids)
}

func (e *Endpoint) dropRevokedEmbedSessions(active map[[8]byte]bool) {
	e.reliableMu.Lock()
	sessions := make([]*reliableSession, 0, len(e.reliable))
	for _, s := range e.reliable {
		sessions = append(sessions, s)
	}
	e.reliableMu.Unlock()
	for _, s := range sessions {
		s.mu.Lock()
		revoked := s.clientAuthed && !active[s.embedKeyID]
		s.mu.Unlock()
		if revoked {
			s.close()
		}
	}
}

func (e *Endpoint) watchKeyBundle(ctx context.Context) {
	if e.cfg.KeyWatchURL != "" {
		for {
			_ = keybundle.Watch(ctx, e.cfg.KeyWatchURL, e.applyEmbedKeys)
			if ctx.Err() != nil {
				return
			}
			time.Sleep(2 * time.Second)
		}
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.refreshEmbedKeys()
		}
	}
}

func (s *reliableSession) onKeyExchange(payload []byte) ([]byte, bool) {
	if len(payload) < 32 {
		return nil, false
	}
	pub := payload[:32]
	var clientSig []byte
	if len(payload) > 32 {
		clientSig = payload[32:]
	}
	s.mu.Lock()
	priv := s.ecdhPriv
	requireClient := s.requireClient
	embedKeys := s.embedKeys
	s.mu.Unlock()
	if priv == nil {
		return nil, false
	}
	if requireClient {
		if !tunnel.VerifySessionClientAuthPayload(embedKeys, s.id, pub, s.endpointPub, clientSig) {
			return nil, false
		}
		if len(clientSig) >= 8 {
			s.mu.Lock()
			copy(s.embedKeyID[:], clientSig[:8])
			s.clientAuthed = true
			s.mu.Unlock()
		}
	}
	peer, err := ecdh.X25519().NewPublicKey(pub)
	if err != nil {
		return nil, false
	}
	shared, err := priv.ECDH(peer)
	if err != nil {
		return nil, false
	}
	key, err := tunnel.DeriveSessionKey(shared, s.id)
	if err != nil {
		return nil, false
	}
	aead, err := tunnel.NewAEAD(key)
	if err != nil {
		return nil, false
	}
	var sig []byte
	if len(s.signKey) > 0 {
		sig = tunnel.SignSessionAuthAck(s.signKey, s.id, pub, s.endpointPub)
	}
	s.mu.Lock()
	s.aead = aead
	s.cond.Broadcast()
	s.mu.Unlock()
	return sig, true
}

func (s *reliableSession) encode(seq uint32, plaintext []byte) []byte {
	if s.aead == nil {
		return plaintext
	}
	return tunnel.SealSession(s.aead, s.id, 1, seq, plaintext)
}

func (s *reliableSession) selectConn(conn net.Conn) {
	s.mu.Lock()
	s.sendConn = conn
	s.lastSeen = time.Now()
	seqs := make([]uint32, 0, len(s.sendBuf))
	for seq := range s.sendBuf {
		seqs = append(seqs, seq)
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	payloads := make([][]byte, len(seqs))
	for i, seq := range seqs {
		payloads[i] = s.encode(seq, s.sendBuf[seq])
	}
	s.mu.Unlock()
	for i, seq := range seqs {
		_ = tunnel.WriteFrame(conn, tunnel.Frame{
			Type: tunnel.TypeData, Session: s.id, Seq: seq, Payload: payloads[i],
		})
	}
}

func (s *reliableSession) halfClose() {
	s.mu.Lock()
	backend := s.backend
	s.mu.Unlock()
	if cw, ok := backend.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

func (s *reliableSession) detach(conn net.Conn) {
	s.mu.Lock()
	delete(s.conns, conn)
	s.mu.Unlock()
}

func (s *reliableSession) onData(conn net.Conn, f tunnel.Frame) {
	s.mu.Lock()
	s.lastSeen = time.Now()
	if s.closed {
		s.mu.Unlock()
		return
	}
	payload := f.Payload
	if s.aead != nil {
		plain, err := tunnel.OpenSession(s.aead, s.id, 0, f.Seq, f.Payload)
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
		_, _ = s.backend.Write(payload)
		s.recvNext++
		for {
			next, ok := s.recvBuf[s.recvNext]
			if !ok {
				break
			}
			delete(s.recvBuf, s.recvNext)
			_, _ = s.backend.Write(next)
			s.recvNext++
		}
	} else {
		s.recvBuf[f.Seq] = append([]byte(nil), payload...)
	}
	ack := s.recvNext - 1
	ranges := s.sackRangesLocked()
	s.mu.Unlock()
	_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeAck, Session: s.id, Seq: ack})
	if len(ranges) > 0 {
		_ = tunnel.WriteFrame(conn, tunnel.Frame{
			Type: tunnel.TypeSack, Session: s.id, Seq: ack,
			Payload: tunnel.EncodeSACK(ranges),
		})
	}
}

func (s *reliableSession) sackRangesLocked() []tunnel.SACKRange {
	if len(s.recvBuf) == 0 {
		return nil
	}
	seqs := make([]uint32, 0, len(s.recvBuf))
	for seq := range s.recvBuf {
		if seq > s.recvNext {
			seqs = append(seqs, seq)
		}
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	var out []tunnel.SACKRange
	for _, seq := range seqs {
		if len(out) == 0 || seq > out[len(out)-1].End+1 {
			out = append(out, tunnel.SACKRange{Start: seq, End: seq})
		} else if seq > out[len(out)-1].End {
			out[len(out)-1].End = seq
		}
	}
	return out
}

func (s *reliableSession) onAck(ack uint32) {
	s.mu.Lock()
	for seq, payload := range s.sendBuf {
		if seq <= ack {
			s.unacked -= len(payload)
			delete(s.sendBuf, seq)
		}
	}
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *reliableSession) readBackend(id uint64, e *Endpoint) {
	buf := make([]byte, 32*1024)
	for {
		s.mu.Lock()
		for s.encrypted && s.aead == nil && !s.closed {
			s.cond.Wait()
		}
		if s.closed {
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		n, err := s.backend.Read(buf)
		if err != nil {
			s.mu.Lock()
			active := s.sendConn
			s.mu.Unlock()
			if active != nil {
				_ = tunnel.WriteFrame(active, tunnel.Frame{Type: tunnel.TypeFin, Session: s.id})
			}
			e.removeSession(id)
			return
		}
		if n == 0 {
			continue
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		seq := s.sendNext
		s.sendNext++
		s.sendBuf[seq] = append([]byte(nil), buf[:n]...)
		s.unacked += n
		s.lastSeen = time.Now()
		for s.unacked > s.maxUnacked && !s.closed {
			s.cond.Wait()
		}
		wire := s.encode(seq, buf[:n])
		active := s.sendConn
		s.mu.Unlock()
		if active != nil {
			_ = tunnel.WriteFrame(active, tunnel.Frame{
				Type: tunnel.TypeData, Session: s.id, Seq: seq, Payload: wire,
			})
		}
	}
}

func (s *reliableSession) close() {
	s.mu.Lock()
	s.closed = true
	s.cond.Broadcast()
	if s.backend != nil {
		_ = s.backend.Close()
	}
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.conns = nil
	s.sendConn = nil
	s.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (e *Endpoint) cleanupReliable(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.reliableMu.Lock()
			for id, s := range e.reliable {
				s.mu.Lock()
				idle := time.Since(s.lastSeen)
				s.mu.Unlock()
				if idle > 5*time.Minute {
					delete(e.reliable, id)
					s.close()
				}
			}
			e.reliableMu.Unlock()
		}
	}
}
