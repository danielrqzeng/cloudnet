package probe

import (
	"context"
	"encoding/binary"
	"time"

	"github.com/yourorg/cloudnet/internal/matrix"
	"github.com/yourorg/cloudnet/internal/tunnel"
)

// Probe measures RTT to one peer by opening a short-lived QUIC stream and
// exchanging PING/PONG frames.
type Probe struct {
	link     *tunnel.Link
	self     uint32
	peer     uint32
	store    *matrix.Store
	interval time.Duration
}

func New(link *tunnel.Link, self, peer uint32, store *matrix.Store, interval time.Duration) *Probe {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	return &Probe{link: link, self: self, peer: peer, store: store, interval: interval}
}

func (p *Probe) Run(ctx context.Context) {
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.once(ctx)
		}
	}
}

func (p *Probe) once(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()

	stream, err := p.link.OpenStream(ctx)
	if err != nil {
		p.store.Observe(p.self, p.peer, 0, 1)
		return
	}
	defer stream.Close()

	var payload [8]byte
	binary.BigEndian.PutUint64(payload[:], uint64(time.Now().UnixNano()))
	start := time.Now()
	if err := tunnel.WriteFrame(stream, tunnel.Frame{Type: tunnel.TypePing, Session: 1, Payload: payload[:]}); err != nil {
		p.store.Observe(p.self, p.peer, 0, 1)
		return
	}
	f, err := tunnel.ReadFrame(stream)
	if err != nil || f.Type != tunnel.TypePong {
		p.store.Observe(p.self, p.peer, 0, 1)
		return
	}
	rtt := float64(time.Since(start).Microseconds()) / 1000.0
	// Links are bidirectional; record both directions so a passive node can
	// be routed to by the peer it dialed.
	p.store.Observe(p.self, p.peer, rtt, 0)
	p.store.Observe(p.peer, p.self, rtt, 0)
}
