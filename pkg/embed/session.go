package embed

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/yourorg/cloudnet/internal/tunnel"
)

// DialSession opens a reliable sequenced byte stream over one or more proxy
// ingress channels. The session can resume on another ingress after failure.
func (n *Node) DialSession(ctx context.Context, nodeID uint32, port uint16, ingresses []string) (net.Conn, error) {
	if len(ingresses) == 0 {
		return nil, fmt.Errorf("no proxy ingress")
	}
	s := &sessionConn{
		ctx: ctx, nodeID: nodeID, port: port, ingresses: ingresses,
		id:      uint64(time.Now().UnixNano()),
		sendSeq: 1, recvNext: 1,
		sendBuf: make(map[uint32][]byte), recvBuf: make(map[uint32][]byte),
	}
	s.cond = sync.NewCond(&s.mu)
	s.mu.Lock()
	err := s.openLocked()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return s, nil
}

type sessionConn struct {
	ctx       context.Context
	nodeID    uint32
	port      uint16
	ingresses []string
	id        uint64

	mu       sync.Mutex
	cond     *sync.Cond
	conn     net.Conn
	idx      int
	gen      uint64
	sendSeq  uint32
	recvNext uint32
	sendBuf  map[uint32][]byte
	recvBuf  map[uint32][]byte
	readBuf  bytes.Buffer
	closed   bool
}

func (s *sessionConn) openLocked() error {
	for s.idx < len(s.ingresses) {
		addr := s.ingresses[s.idx]
		var d net.Dialer
		conn, err := d.DialContext(s.ctx, "tcp", addr)
		if err != nil {
			s.idx++
			continue
		}
		open := tunnel.Frame{
			Type: tunnel.TypeOpen, Flags: tunnel.FlagSession,
			Session: s.id, DstNode: s.nodeID,
			Payload: tunnel.PortPayload(s.port),
		}
		if err := tunnel.WriteFrame(conn, open); err != nil {
			_ = conn.Close()
			s.idx++
			continue
		}
		s.conn = conn
		s.gen++
		go s.readLoop(s.gen, conn)
		return nil
	}
	return fmt.Errorf("no reachable proxy ingress")
}

func (s *sessionConn) readLoop(gen uint64, conn net.Conn) {
	for {
		f, err := tunnel.ReadFrame(conn)
		if err != nil {
			s.reconnect(gen)
			return
		}
		switch f.Type {
		case tunnel.TypeData:
			s.onData(conn, f)
		case tunnel.TypeAck:
			s.onAck(f.Seq)
		case tunnel.TypeRst, tunnel.TypeFin:
			s.reconnect(gen)
			return
		}
	}
}

func (s *sessionConn) reconnect(gen uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || gen != s.gen {
		return
	}
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
	s.idx++
	if err := s.openLocked(); err != nil {
		s.closed = true
		s.cond.Broadcast()
		return
	}
	// resend unacked
	seqs := make([]uint32, 0, len(s.sendBuf))
	for seq := range s.sendBuf {
		seqs = append(seqs, seq)
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	for _, seq := range seqs {
		_ = tunnel.WriteFrame(s.conn, tunnel.Frame{
			Type: tunnel.TypeData, Session: s.id, Seq: seq, Payload: s.sendBuf[seq],
		})
	}
}

func (s *sessionConn) onData(conn net.Conn, f tunnel.Frame) {
	s.mu.Lock()
	if f.Seq < s.recvNext {
		s.mu.Unlock()
		return
	}
	if f.Seq == s.recvNext {
		s.readBuf.Write(f.Payload)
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
		s.recvBuf[f.Seq] = append([]byte(nil), f.Payload...)
	}
	ack := s.recvNext - 1
	s.cond.Broadcast()
	s.mu.Unlock()
	_ = tunnel.WriteFrame(conn, tunnel.Frame{Type: tunnel.TypeAck, Session: s.id, Seq: ack})
}

func (s *sessionConn) onAck(ack uint32) {
	s.mu.Lock()
	for seq := range s.sendBuf {
		if seq <= ack {
			delete(s.sendBuf, seq)
		}
	}
	s.mu.Unlock()
}

func (s *sessionConn) Write(b []byte) (int, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, fmt.Errorf("closed")
	}
	if s.conn == nil {
		if err := s.openLocked(); err != nil {
			s.mu.Unlock()
			return 0, err
		}
	}
	done := 0
	for done < len(b) {
		n := len(b) - done
		if n > 32*1024 {
			n = 32 * 1024
		}
		seq := s.sendSeq
		s.sendSeq++
		s.sendBuf[seq] = append([]byte(nil), b[done:done+n]...)
		conn := s.conn
		s.mu.Unlock()
		if err := tunnel.WriteFrame(conn, tunnel.Frame{
			Type: tunnel.TypeData, Session: s.id, Seq: seq, Payload: b[done : done+n],
		}); err != nil {
			s.mu.Lock()
			gen := s.gen
			s.mu.Unlock()
			s.reconnect(gen)
			s.mu.Lock()
			if s.closed {
				s.mu.Unlock()
				return done, err
			}
		} else {
			s.mu.Lock()
		}
		done += n
	}
	s.mu.Unlock()
	return len(b), nil
}

func (s *sessionConn) Read(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.readBuf.Len() == 0 {
		if s.closed {
			return 0, fmt.Errorf("closed")
		}
		s.cond.Wait()
	}
	return s.readBuf.Read(b)
}

func (s *sessionConn) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.conn != nil {
		_ = tunnel.WriteFrame(s.conn, tunnel.Frame{Type: tunnel.TypeFin, Session: s.id})
		_ = s.conn.Close()
	}
	s.cond.Broadcast()
	return nil
}

func (s *sessionConn) LocalAddr() net.Addr { return packetAddr(fmt.Sprintf("session-%d", s.id)) }
func (s *sessionConn) RemoteAddr() net.Addr {
	return packetAddr(fmt.Sprintf("node-%d:%d", s.nodeID, s.port))
}
func (s *sessionConn) SetDeadline(time.Time) error      { return nil }
func (s *sessionConn) SetReadDeadline(time.Time) error  { return nil }
func (s *sessionConn) SetWriteDeadline(time.Time) error { return nil }
