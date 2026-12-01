package embed

import (
	"context"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	crand "crypto/rand"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/keybundle"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

// DialPacket opens a UDP-like connection through the overlay.
func (n *Node) DialPacket(ctx context.Context, nodeID uint32, port uint16) (net.PacketConn, error) {
	return n.DialPacketMulti(ctx, nodeID, port, n.ingresses())
}

// DialPacketMulti opens the first reachable ingress as primary with the rest
// as standby.
func (n *Node) DialPacketMulti(ctx context.Context, nodeID uint32, port uint16, ingresses []string) (net.PacketConn, error) {
	return newPacketConn(ctx, nodeID, port, ingresses, false, n.cfg)
}

// DialPacketDual opens every reachable ingress and duplicates datagrams.
func (n *Node) DialPacketDual(ctx context.Context, nodeID uint32, port uint16, ingresses []string) (net.PacketConn, error) {
	return newPacketConn(ctx, nodeID, port, ingresses, true, n.cfg)
}

func newPacketConn(ctx context.Context, nodeID uint32, port uint16, ingresses []string, dual bool, cfg Config) (*packetConn, error) {
	if len(ingresses) == 0 {
		return nil, fmt.Errorf("proxy ingress is not configured")
	}
	p := &packetConn{
		ctx: ctx, nodeID: nodeID, port: port, ingresses: ingresses, dual: dual,
		session:   uint64(time.Now().UnixNano()),
		remote:    packetAddr(fmt.Sprintf("node-%d:%d", nodeID, port)),
		datagrams: make(chan []byte, 512),
		done:      make(chan struct{}),
		wake:      make(chan struct{}, 1),
		opened:    make(map[int]bool),
	}
	p.cond = sync.NewCond(&p.mu)
	p.now = cfg.Now
	if p.now == nil {
		p.now = time.Now
	}
	if err := p.initSecurity(ctx, cfg); err != nil {
		return nil, err
	}
	p.mu.Lock()
	err := p.openLocked()
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	go p.heartbeat()
	return p, nil
}

func (n *Node) ingresses() []string {
	out := make([]string, 0, len(n.cfg.ProxyIngresses)+1)
	seen := map[string]bool{}
	for _, addr := range append(n.cfg.ProxyIngresses, n.cfg.ProxyIngress) {
		if addr != "" && !seen[addr] {
			out = append(out, addr)
			seen[addr] = true
		}
	}
	return out
}

type packetAddr string

// Network implements net.Addr.
func (a packetAddr) Network() string { return "udp" }

// String implements net.Addr.
func (a packetAddr) String() string { return string(a) }

type packetPath struct {
	idx      int
	conn     net.Conn
	lastSeen atomic.Int64
}

type packetConn struct {
	mu        sync.Mutex
	ctx       context.Context
	nodeID    uint32
	port      uint16
	ingresses []string
	opened    map[int]bool
	paths     []*packetPath
	dual      bool
	session   uint64
	remote    net.Addr
	seq       uint32
	wmu       sync.Mutex
	rmu       sync.Mutex
	closed    bool

	datagrams chan []byte
	done      chan struct{}
	wake      chan struct{}
	readDL    time.Time
	now       func() time.Time

	cond         *sync.Cond
	aead         cipher.AEAD
	encrypted    bool
	ecdh         bool
	clientAuth   bool
	authRequired bool
	keyExchange  []byte
	embedPub     []byte
	endpointPub  []byte
	signingKeys  []ed25519.PublicKey
	keyVerified  bool
	keyErr       error
}

func (p *packetConn) initSecurity(ctx context.Context, cfg Config) error {
	if len(cfg.EndpointPublicKey) > 0 {
		priv, err := ecdh.X25519().GenerateKey(crand.Reader)
		if err != nil {
			return err
		}
		peer, err := ecdh.X25519().NewPublicKey(cfg.EndpointPublicKey)
		if err != nil {
			return err
		}
		shared, err := priv.ECDH(peer)
		if err != nil {
			return err
		}
		key, err := tunnel.DeriveSessionKey(shared, p.session)
		if err != nil {
			return err
		}
		aead, err := tunnel.NewAEAD(key)
		if err != nil {
			return err
		}
		p.aead, p.encrypted, p.ecdh = aead, true, true
		p.embedPub = priv.PublicKey().Bytes()
		p.endpointPub = cfg.EndpointPublicKey
		p.keyExchange = append([]byte(nil), p.embedPub...)
		if len(cfg.EmbedSigningKey) > 0 {
			var signKey ed25519.PrivateKey
			switch len(cfg.EmbedSigningKey) {
			case ed25519.SeedSize:
				signKey = ed25519.NewKeyFromSeed(cfg.EmbedSigningKey)
			case ed25519.PrivateKeySize:
				signKey = ed25519.PrivateKey(append([]byte(nil), cfg.EmbedSigningKey...))
			default:
				return fmt.Errorf("embed signing key must be 32/64 bytes")
			}
			auth := tunnel.SignSessionClientAuthPayload(signKey, p.session, p.embedPub, p.endpointPub)
			p.keyExchange = append(p.keyExchange, auth...)
			p.clientAuth = true
		}
		for _, raw := range append([][]byte{cfg.EndpointSigningKey}, cfg.EndpointSigningKeys...) {
			if len(raw) == 0 {
				continue
			}
			if len(raw) != ed25519.PublicKeySize {
				return fmt.Errorf("endpoint signing key must be 32 bytes")
			}
			p.signingKeys = append(p.signingKeys, ed25519.PublicKey(append([]byte(nil), raw...)))
		}
		if cfg.KeyBundleURL != "" {
			if keys, err := keybundle.Fetch(ctx, cfg.KeyBundleURL); err == nil {
				p.signingKeys = append(p.signingKeys, keys...)
			}
		}
		p.authRequired = len(p.signingKeys) > 0
	} else if len(cfg.SessionKey) > 0 {
		aead, err := tunnel.NewAEAD(cfg.SessionKey)
		if err != nil {
			return err
		}
		p.aead, p.encrypted = aead, true
	}
	return nil
}

func (p *packetConn) encode(seq uint32, plaintext []byte) []byte {
	if p.aead == nil {
		return plaintext
	}
	return tunnel.SealSession(p.aead, p.session, 0, seq, plaintext)
}

func (p *packetConn) decode(seq uint32, ciphertext []byte) ([]byte, error) {
	if p.aead == nil {
		return ciphertext, nil
	}
	return tunnel.OpenSession(p.aead, p.session, 1, seq, ciphertext)
}

func (p *packetConn) openLocked() error {
	for i := 0; i < len(p.ingresses); i++ {
		if p.opened[i] {
			continue
		}
		p.opened[i] = true
		addr := p.ingresses[i]
		var d net.Dialer
		conn, err := d.DialContext(p.ctx, "tcp", addr)
		if err != nil {
			continue
		}
		flags := tunnel.FlagUDP
		if p.encrypted {
			flags |= tunnel.FlagEncrypted
		}
		if p.ecdh {
			flags |= tunnel.FlagECDH
		}
		if p.authRequired {
			flags |= tunnel.FlagAuth
		}
		if p.clientAuth {
			flags |= tunnel.FlagClientAuth
		}
		open := tunnel.Frame{
			Type: tunnel.TypeOpen, Flags: flags,
			Session: p.session, DstNode: p.nodeID,
			Payload: tunnel.PortPayload(p.port),
		}
		if err := tunnel.WriteFrame(conn, open); err != nil {
			_ = conn.Close()
			continue
		}
		if p.keyExchange != nil {
			if err := tunnel.WriteFrame(conn, tunnel.Frame{
				Type: tunnel.TypeKeyExchange, Session: p.session, Payload: p.keyExchange,
			}); err != nil {
				_ = conn.Close()
				continue
			}
		}
		path := &packetPath{idx: i, conn: conn}
		path.lastSeen.Store(time.Now().UnixNano())
		p.paths = append(p.paths, path)
		go p.readLoop(path)
		if !p.dual {
			return nil
		}
	}
	if len(p.paths) == 0 {
		return fmt.Errorf("no reachable proxy ingress")
	}
	return nil
}

func (p *packetConn) readLoop(path *packetPath) {
	for {
		f, err := tunnel.ReadFrame(path.conn)
		if err != nil {
			p.dropPath(path)
			return
		}
		path.lastSeen.Store(time.Now().UnixNano())
		switch f.Type {
		case tunnel.TypeDatagram:
			plain, err := p.decode(f.Seq, f.Payload)
			if err != nil {
				continue
			}
			cp := append([]byte(nil), plain...)
			select {
			case p.datagrams <- cp:
			case <-p.done:
				return
			}
		case tunnel.TypeKeyExchangeAck:
			p.mu.Lock()
			if len(p.signingKeys) > 0 {
				if !tunnel.VerifySessionAuthAck(p.signingKeys, p.session, p.embedPub, p.endpointPub, f.Payload) {
					p.keyErr = fmt.Errorf("endpoint key exchange signature invalid")
				} else {
					p.keyVerified = true
				}
			}
			p.cond.Broadcast()
			p.mu.Unlock()
		case tunnel.TypePong:
		case tunnel.TypeRst, tunnel.TypeFin:
			p.dropPath(path)
			return
		}
	}
}

func (p *packetConn) dropPath(path *packetPath) {
	p.mu.Lock()
	found := false
	for i, pp := range p.paths {
		if pp == path {
			p.paths = append(p.paths[:i], p.paths[i+1:]...)
			found = true
			break
		}
	}
	if !found || p.closed {
		p.mu.Unlock()
		return
	}
	_ = path.conn.Close()
	empty := len(p.paths) == 0
	if empty {
		if p.dual {
			p.closed = true
			close(p.done)
		} else if err := p.openLocked(); err != nil {
			p.closed = true
			close(p.done)
		}
	}
	p.mu.Unlock()
}

func (p *packetConn) heartbeat() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-ticker.C:
			p.mu.Lock()
			paths := append([]*packetPath(nil), p.paths...)
			p.mu.Unlock()
			for _, path := range paths {
				if time.Since(time.Unix(0, path.lastSeen.Load())) > 3*time.Second {
					p.dropPath(path)
					continue
				}
				p.wmu.Lock()
				_ = tunnel.WriteFrame(path.conn, tunnel.Frame{
					Type: tunnel.TypePing, Session: p.session,
					Payload: []byte(time.Now().Format(time.RFC3339Nano)),
				})
				p.wmu.Unlock()
			}
		}
	}
}

// WriteTo sends one datagram over all active paths.
func (p *packetConn) WriteTo(b []byte, _ net.Addr) (int, error) {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return 0, fmt.Errorf("closed")
	}
	deadline := time.Now().Add(5 * time.Second)
	for p.authRequired && !p.keyVerified && p.keyErr == nil && !p.closed {
		if time.Now().After(deadline) {
			p.mu.Unlock()
			return 0, fmt.Errorf("key exchange timeout")
		}
		timer := time.AfterFunc(100*time.Millisecond, p.cond.Broadcast)
		p.cond.Wait()
		timer.Stop()
	}
	if p.keyErr != nil {
		err := p.keyErr
		p.mu.Unlock()
		return 0, err
	}
	if len(p.paths) == 0 && !p.dual {
		if err := p.openLocked(); err != nil {
			p.mu.Unlock()
			return 0, err
		}
	}
	paths := append([]*packetPath(nil), p.paths...)
	p.seq++
	seq := p.seq
	payload := p.encode(seq, b)
	p.mu.Unlock()

	if len(paths) == 0 {
		return 0, fmt.Errorf("no active path")
	}
	ok := false
	for _, path := range paths {
		if err := tunnel.WriteFrame(path.conn, tunnel.Frame{
			Type: tunnel.TypeDatagram, Session: p.session, Seq: seq,
			Stream: uint32(p.now().UnixMilli()), Payload: payload,
		}); err != nil {
			p.dropPath(path)
			continue
		}
		ok = true
	}
	if !ok {
		return 0, fmt.Errorf("write failed on all paths")
	}
	return len(b), nil
}

// ReadFrom receives one datagram with its synthetic source address.
func (p *packetConn) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		select {
		case data := <-p.datagrams:
			return copy(b, data), p.remote, nil
		case <-p.done:
			return 0, nil, fmt.Errorf("closed")
		case <-p.wake:
		case <-p.deadlineTimer():
			return 0, nil, timeoutError{}
		}
	}
}

func (p *packetConn) deadlineTimer() <-chan time.Time {
	p.mu.Lock()
	dl := p.readDL
	p.mu.Unlock()
	if dl.IsZero() {
		return nil
	}
	d := time.Until(dl)
	if d <= 0 {
		ch := make(chan time.Time, 1)
		ch <- time.Now()
		return ch
	}
	return time.After(d)
}

type timeoutError struct{}

// Error implements net.Error.
func (timeoutError) Error() string { return "i/o timeout" }

// Timeout implements net.Error.
func (timeoutError) Timeout() bool { return true }

// Temporary implements net.Error.
func (timeoutError) Temporary() bool { return true }

// Close closes the packet connection.
func (p *packetConn) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	if p.cond != nil {
		p.cond.Broadcast()
	}
	close(p.done)
	var err error
	for _, path := range p.paths {
		if e := path.conn.Close(); e != nil {
			err = e
		}
	}
	p.paths = nil
	return err
}

// LocalAddr returns the remote destination address.
func (p *packetConn) LocalAddr() net.Addr { return p.remote }

// SetDeadline sets the read/write deadline.
func (p *packetConn) SetDeadline(t time.Time) error {
	p.mu.Lock()
	p.readDL = t
	for _, path := range p.paths {
		_ = path.conn.SetDeadline(t)
	}
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return nil
}

// SetReadDeadline sets the read deadline.
func (p *packetConn) SetReadDeadline(t time.Time) error { return p.SetDeadline(t) }

// SetWriteDeadline is a no-op.
func (p *packetConn) SetWriteDeadline(time.Time) error { return nil }

// PathCount returns the number of active paths.
func (p *packetConn) PathCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.paths)
}
