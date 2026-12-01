package probe

import (
	"context"
	"encoding/binary"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

// Probe measures RTT to one peer by opening a short-lived QUIC stream and
// exchanging PING/PONG frames.
type Probe struct {
	link     tunnel.Linker
	self     uint32
	peer     uint32
	store    *matrix.Store
	interval *Interval
}

// New creates a fixed-interval link probe.
func New(link tunnel.Linker, self, peer uint32, store *matrix.Store, interval time.Duration) *Probe {
	return NewDynamic(link, self, peer, store, NewInterval(interval))
}

// NewDynamic creates a probe with a hot-reloadable interval.
func NewDynamic(link tunnel.Linker, self, peer uint32, store *matrix.Store, interval *Interval) *Probe {
	return &Probe{link: link, self: self, peer: peer, store: store, interval: interval}
}

// Run probes the peer until ctx is canceled.
func (p *Probe) Run(ctx context.Context) {
	for {
		timer := time.NewTimer(p.interval.Duration())
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			p.once(ctx)
		case <-p.interval.Wake():
			timer.Stop()
		}
	}
}

func (p *Probe) once(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()

	stream, err := p.link.Open(ctx)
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
