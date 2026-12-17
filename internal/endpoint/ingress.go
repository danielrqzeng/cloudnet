package endpoint

import (
	"context"
	"net"
	"sync/atomic"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/sessionstats"
	"github.com/danielrqzeng/cloudnet/internal/trafficstats"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

// forwardIngress 把 endpoint 接受的外部连接转成一条 FlagIngress 流，
// 经 EdgeLink 送到租约持有者 embed。代理只按 DstNode 转发，不解析元数据。
func (e *Endpoint) forwardIngress(ls *lease, conn net.Conn) {
	defer conn.Close()
	createdAt := e.clock.Now().Unix()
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
	})
	if err != nil {
		_ = stream.Close()
		return
	}
	streamID := atomic.AddUint64(&e.ingressSeq, 1)
	f := tunnel.Frame{
		Type:    tunnel.TypeOpen,
		SrcNode: e.cfg.NodeID,
		DstNode: ls.owner,
		Flags:   tunnel.FlagIngress,
		Session: streamID,
		Payload: meta,
	}
	if err := tunnel.WriteFrame(stream, f); err != nil {
		_ = stream.Close()
		return
	}
	edge := &edgeConn{stream: stream}
	var sess *sessionstats.Session
	if e.cfg.SessionStats != nil {
		sess = e.cfg.SessionStats.Start(createdAt)
		defer sess.Close()
	}
	if e.cfg.Traffic == nil && sess == nil {
		bridge(conn, edge)
		return
	}
	bridgeStats(conn, edge,
		func(n int) {
			if e.cfg.Traffic != nil {
				e.cfg.Traffic.Add(trafficstats.DirOut, e.cfg.NodeID, peer, 1, uint64(n))
			}
			if sess != nil {
				sess.AddSelf(1, uint64(n))
			}
		},
		func(n int) {
			if e.cfg.Traffic != nil {
				e.cfg.Traffic.Add(trafficstats.DirIn, peer, e.cfg.NodeID, 1, uint64(n))
			}
			if sess != nil {
				sess.AddExternal(1, uint64(n))
			}
		})
}
