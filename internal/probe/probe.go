package probe

import (
	"context"
	"encoding/binary"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

// Probe 通过打开短生命周期的 QUIC 流并交换 PING/PONG 帧，
// 测量到某个对等节点的 RTT。
type Probe struct {
	link     transport.Linker
	self     uint32
	peer     uint32
	store    *matrix.Store
	interval *Interval
}

// New 创建一个固定间隔的链路探测器。
func New(link transport.Linker, self, peer uint32, store *matrix.Store, interval time.Duration) *Probe {
	return NewDynamic(link, self, peer, store, NewInterval(interval))
}

// NewDynamic 创建一个带可热更新间隔的探测器。
func NewDynamic(link transport.Linker, self, peer uint32, store *matrix.Store, interval *Interval) *Probe {
	return &Probe{
		link:     link,
		self:     self,
		peer:     peer,
		store:    store,
		interval: interval,
	}
}

// Run 探测对等节点，直到 ctx 被取消。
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
	if err := tunnel.WriteFrame(stream, tunnel.Frame{
		Type:    tunnel.TypePing,
		Session: 1,
		Payload: payload[:],
	}); err != nil {
		p.store.Observe(p.self, p.peer, 0, 1)
		return
	}
	f, err := tunnel.ReadFrame(stream)
	if err != nil || f.Type != tunnel.TypePong {
		p.store.Observe(p.self, p.peer, 0, 1)
		return
	}
	rtt := float64(time.Since(start).Microseconds()) / 1000.0
	// 只记录本节点观测到的有向边 self -> peer。反向边由 peer
	// 自己的探测器维护，不能由本端代写。
	p.store.Observe(p.self, p.peer, rtt, 0)
}
