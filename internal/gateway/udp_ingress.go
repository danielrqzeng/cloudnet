package gateway

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/sessionstats"
	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// udpFlow 是某个外部 UDP 客户端到 embed 的一条 overlay 流。
type udpFlow struct {
	stream    transportStream
	remote    *net.UDPAddr
	leaseID   string
	writeMu   sync.Mutex
	session   *sessionstats.Session
	sessionID uint64
	telemetry *sessiontelemetry.Recorder
	packExt   atomic.Uint64
	byteExt   atomic.Uint64
	packSelf  atomic.Uint64
	byteSelf  atomic.Uint64
	finished  atomic.Bool
	idleMu    sync.Mutex
	idle      *time.Timer
	idleSeq   uint64
}

func (f *udpFlow) touchIdle() {
	f.idleMu.Lock()
	if f.finished.Load() {
		f.idleMu.Unlock()
		return
	}
	if f.idle != nil {
		f.idle.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(60*time.Second, func() {
		f.idleMu.Lock()
		same := f.idle == timer
		f.idleMu.Unlock()
		if same {
			_ = f.stream.Close()
		}
	})
	f.idle = timer
	f.idleMu.Unlock()
}

func (f *udpFlow) finish(e *Engine) {
	if f.telemetry == nil || !f.finished.CompareAndSwap(false, true) {
		return
	}
	f.idleMu.Lock()
	if f.idle != nil {
		f.idle.Stop()
	}
	f.idleMu.Unlock()
	f.telemetry.Finish(f.sessionID, sessiontelemetry.DirectionOut, e.clock.Now().Unix(), nil,
		f.packSelf.Load(), f.byteSelf.Load())
}

// transportStream 是 flow 需要的最小流接口，便于测试替换。
type transportStream interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Close() error
}

// readUDPLease 持续读取租约的 UDP socket，并把每个客户端的数据报送到 embed。
func (e *Engine) readUDPLease(ls *lease, pc net.PacketConn) {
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
func (e *Engine) forwardUDP(ls *lease, remote *net.UDPAddr, payload []byte) {
	createdTime := e.clock.Now()
	createdAt := createdTime.Unix()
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
			Telemetry:    e.cfg.Telemetry != nil,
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
			Session: e.newSessionID(ls, types.NetworkUDP, remote.String(), createdTime),
			Payload: meta,
		}
		if err := tunnel.WriteFrame(stream, f); err != nil {
			_ = stream.Close()
			e.udpMu.Unlock()
			return
		}
		flow = &udpFlow{stream: stream, remote: remote, leaseID: ls.id, sessionID: f.Session}
		ls.addStream(key, stream)
		e.udpFlows[key] = flow
		if e.cfg.Telemetry != nil {
			flow.telemetry = e.cfg.Telemetry
			flow.telemetry.Begin(sessiontelemetry.Record{
				SessionID:     flow.sessionID,
				NodeID:        e.cfg.NodeID,
				Direction:     sessiontelemetry.DirectionOut,
				GatewayNodeID: e.cfg.NodeID,
				TargetNodeID:  ls.owner,
				Protocol:      types.NetworkUDP,
				CapabilityID:  ls.cap.ID,
				Port:          ls.port,
				Remote:        remote.String(),
				Start:         createdAt,
				Nodes:         []uint32{ls.owner, e.cfg.NodeID},
			})
		}
		created = true
	}
	e.udpMu.Unlock()
	flow.touchIdle()

	flow.writeMu.Lock()
	defer flow.writeMu.Unlock()
	if err := tunnel.WriteFrame(flow.stream, tunnel.Frame{
		Type:    tunnel.TypeDatagram,
		Stream:  uint32(e.clock.Now().UnixMilli()),
		Payload: payload,
	}); err != nil {
		_ = flow.stream.Close()
		ls.removeStream(key)
		e.udpMu.Lock()
		if e.udpFlows[key] == flow {
			delete(e.udpFlows, key)
		}
		e.udpMu.Unlock()
		flow.finish(e)
		return
	}
	if created {
		flow.packExt.Add(1)
		flow.byteExt.Add(uint64(len(payload)))
		if e.cfg.SessionStats != nil {
			flow.session = e.cfg.SessionStats.Start(createdAt)
			flow.session.AddExternal(1, uint64(len(payload)))
		}
		go e.readUDPFlow(ls, flow, key)
		return
	}
	flow.packExt.Add(1)
	flow.byteExt.Add(uint64(len(payload)))
	if flow.session != nil {
		flow.session.AddExternal(1, uint64(len(payload)))
	}
}

// readUDPFlow 读取 embed 回写的数据报并写回对应客户端。
func (e *Engine) readUDPFlow(ls *lease, flow *udpFlow, key string) {
	defer func() {
		flow.finish(e)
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
		flow.touchIdle()
		if flow.telemetry != nil && f.Stream != 0 {
			ms := float64(e.clock.Now().UnixMilli() - int64(f.Stream))
			if ms >= 0 {
				flow.telemetry.AddLatency(flow.sessionID, sessiontelemetry.DirectionOut, ms)
			}
		}
		if _, err := ls.pc.WriteTo(f.Payload, flow.remote); err != nil {
			return
		}
		if flow.telemetry != nil {
			flow.packSelf.Add(1)
			flow.byteSelf.Add(uint64(len(f.Payload)))
			flow.telemetry.AddTraffic(flow.sessionID, sessiontelemetry.DirectionOut, 1, uint64(len(f.Payload)))
		}
		if flow.session != nil {
			flow.session.AddSelf(1, uint64(len(f.Payload)))
		}
	}
}
