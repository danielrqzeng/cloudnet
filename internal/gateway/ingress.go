package gateway

import (
	"context"
	"net"
	"sync/atomic"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/sessionstats"
	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
	"github.com/danielrqzeng/cloudnet/internal/sessionwire"
	"github.com/danielrqzeng/cloudnet/internal/trafficstats"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

// forwardIngress 把网关接受的外部连接转成一条 FlagIngress 流，
// 经 EdgeLink 送到租约持有者 embed。代理只按 DstNode 转发，不解析元数据。
func (e *Engine) forwardIngress(ls *lease, conn net.Conn) {
	defer conn.Close()
	createdTime := e.clock.Now()
	createdAt := createdTime.Unix()
	edges := e.edgeSnapshot()
	if len(edges) == 0 {
		return
	}
	el := edges[0]
	peer := el.id
	if peer == 0 {
		peer = ls.owner
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := el.link.Open(ctx)
	if err != nil {
		return
	}
	meta, err := tunnel.EncodeControl(tunnel.IngressMeta{
		LeaseID:      ls.id,
		CapabilityID: ls.cap.ID,
		Protocol:     ls.cap.Protocol,
		Remote:       conn.RemoteAddr().String(),
		CreatedAt:    createdAt,
		Telemetry:    e.cfg.Telemetry != nil,
	})
	if err != nil {
		_ = stream.Close()
		return
	}
	sessionID := e.newSessionID(ls, ls.cap.Protocol, conn.RemoteAddr().String(), createdTime)
	f := tunnel.Frame{
		Type:    tunnel.TypeOpen,
		SrcNode: e.cfg.NodeID,
		DstNode: ls.owner,
		Flags:   tunnel.FlagIngress,
		Session: sessionID,
		Payload: meta,
	}
	if err := tunnel.WriteFrame(stream, f); err != nil {
		_ = stream.Close()
		return
	}
	edgeStream := stream
	if e.cfg.Telemetry != nil {
		e.cfg.Telemetry.Begin(sessiontelemetry.Record{
			SessionID:     sessionID,
			NodeID:        e.cfg.NodeID,
			Direction:     sessiontelemetry.DirectionOut,
			GatewayNodeID: e.cfg.NodeID,
			TargetNodeID:  ls.owner,
			Protocol:      ls.cap.Protocol,
			CapabilityID:  ls.cap.ID,
			Port:          ls.port,
			Remote:        conn.RemoteAddr().String(),
			Start:         createdAt,
			Nodes:         []uint32{ls.owner, e.cfg.NodeID},
		})
		edgeStream = sessionwire.New(stream, e.clock.Now, func(sent int64, _ int) {
			ms := float64(e.clock.Now().UnixNano()-sent) / 1e6
			e.cfg.Telemetry.AddLatency(sessionID, sessiontelemetry.DirectionOut, ms)
		})
	}
	edge := &edgeConn{stream: edgeStream}
	var sess *sessionstats.Session
	if e.cfg.SessionStats != nil {
		sess = e.cfg.SessionStats.Start(createdAt)
		defer sess.Close()
	}
	if e.cfg.Traffic == nil && sess == nil && e.cfg.Telemetry == nil {
		bridge(conn, edge)
		return
	}
	var packSelf, packExt atomic.Uint64
	selfBytes, _ := bridgeStats(conn, edge,
		func(n int) {
			packSelf.Add(1)
			if e.cfg.Telemetry != nil {
				e.cfg.Telemetry.AddTraffic(sessionID, sessiontelemetry.DirectionOut, 1, uint64(n))
			}
			if e.cfg.Traffic != nil {
				e.cfg.Traffic.Add(trafficstats.DirOut, e.cfg.NodeID, peer, 1, uint64(n))
			}
			if sess != nil {
				sess.AddSelf(1, uint64(n))
			}
		},
		func(n int) {
			packExt.Add(1)
			if e.cfg.Traffic != nil {
				e.cfg.Traffic.Add(trafficstats.DirIn, peer, e.cfg.NodeID, 1, uint64(n))
			}
			if sess != nil {
				sess.AddExternal(1, uint64(n))
			}
		})
	if e.cfg.Telemetry != nil {
		e.cfg.Telemetry.Finish(sessionID, sessiontelemetry.DirectionOut, e.clock.Now().Unix(), nil,
			packSelf.Load(), selfBytes)
	}
}
