package endpoint

import (
	"context"
	"net"
	"sync"
	"sync/atomic"

	"github.com/danielrqzeng/cloudnet/internal/sessionstats"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// udpFlow 是某个外部 UDP 客户端到 embed 的一条 overlay 流。
type udpFlow struct {
	stream  transportStream
	remote  *net.UDPAddr
	leaseID string
	writeMu sync.Mutex
	session *sessionstats.Session
}

// transportStream 是 flow 需要的最小流接口，便于测试替换。
type transportStream interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Close() error
}

// readUDPLease 持续读取租约的 UDP socket，并把每个客户端的数据报送到 embed。
func (e *Endpoint) readUDPLease(ls *lease, pc net.PacketConn) {
	buf := make([]byte, 65535)
	for {
		n, remote, err := pc.ReadFrom(buf)
		if err != nil {
			return
		}
		addr, ok := remote.(*net.UDPAddr)
		if !ok {
			continue
		}
		e.forwardUDP(ls, addr, append([]byte(nil), buf[:n]...))
	}
}

// forwardUDP 按客户端地址维护一条 overlay 流；首包负责创建流并写 IngressMeta。
func (e *Endpoint) forwardUDP(ls *lease, remote *net.UDPAddr, payload []byte) {
	createdAt := e.clock.Now().Unix()
	key := ls.id + "|" + remote.String()
	e.udpMu.Lock()
	flow := e.udpFlows[key]
	created := false
	if flow == nil {
		if e.leases.Draining() {
			e.udpMu.Unlock()
			return
		}
		edges := e.edgeSnapshot()
		if len(edges) == 0 {
			e.udpMu.Unlock()
			return
		}
		ctx := e.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		stream, err := edges[0].link.Open(ctx)
		if err != nil {
			e.udpMu.Unlock()
			return
		}
		meta, err := tunnel.EncodeControl(tunnel.IngressMeta{
			LeaseID:      ls.id,
			CapabilityID: ls.cap.ID,
			Protocol:     types.NetworkUDP,
			Remote:       remote.String(),
			CreatedAt:    createdAt,
		})
		if err != nil {
			_ = stream.Close()
			e.udpMu.Unlock()
			return
		}
		f := tunnel.Frame{
			Type:    tunnel.TypeOpen,
			SrcNode: e.cfg.NodeID,
			DstNode: ls.owner,
			Flags:   tunnel.FlagIngress,
			Session: atomic.AddUint64(&e.ingressSeq, 1),
			Payload: meta,
		}
		if err := tunnel.WriteFrame(stream, f); err != nil {
			_ = stream.Close()
			e.udpMu.Unlock()
			return
		}
		flow = &udpFlow{stream: stream, remote: remote, leaseID: ls.id}
		ls.addStream(key, stream)
		e.udpFlows[key] = flow
		created = true
	}
	e.udpMu.Unlock()

	flow.writeMu.Lock()
	defer flow.writeMu.Unlock()
	if err := tunnel.WriteFrame(flow.stream, tunnel.Frame{Type: tunnel.TypeDatagram, Payload: payload}); err != nil {
		_ = flow.stream.Close()
		ls.removeStream(key)
		e.udpMu.Lock()
		if e.udpFlows[key] == flow {
			delete(e.udpFlows, key)
		}
		e.udpMu.Unlock()
		return
	}
	if created {
		if e.cfg.SessionStats != nil {
			flow.session = e.cfg.SessionStats.Start(createdAt)
			flow.session.AddExternal(1, uint64(len(payload)))
		}
		go e.readUDPFlow(ls, flow, key)
		return
	}
	if flow.session != nil {
		flow.session.AddExternal(1, uint64(len(payload)))
	}
}

// readUDPFlow 读取 embed 回写的数据报并写回对应客户端。
func (e *Endpoint) readUDPFlow(ls *lease, flow *udpFlow, key string) {
	defer func() {
		if flow.session != nil {
			flow.session.Close()
		}
		_ = flow.stream.Close()
		ls.removeStream(key)
		e.udpMu.Lock()
		delete(e.udpFlows, key)
		e.udpMu.Unlock()
	}()
	for {
		f, err := tunnel.ReadFrame(flow.stream)
		if err != nil {
			return
		}
		if f.Type != tunnel.TypeDatagram {
			continue
		}
		if _, err := ls.pc.WriteTo(f.Payload, flow.remote); err != nil {
			return
		}
		if flow.session != nil {
			flow.session.AddSelf(1, uint64(len(f.Payload)))
		}
	}
}
