package embed

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
	"github.com/danielrqzeng/cloudnet/internal/gateway"
	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// maintainGatewayLink keeps the gateway connected to a proxy even when no
// listener has been created yet. Normal service nodes connect lazily on the
// first Listen/Dial; a gateway must be reachable before that first request.
func (n *Node) maintainGatewayLink() {
	var tracked transport.Multiplexed
	var since time.Time
	unhealthy := 0
	for {
		n.mu.Lock()
		link := n.link
		proxyID := n.proxyID
		closing := n.closing
		n.mu.Unlock()
		if closing {
			return
		}
		if link != nil && link != tracked {
			tracked = link
			since = time.Now()
			unhealthy = 0
		}
		if link != nil && time.Since(since) >= 2*time.Second {
			stale := false
			n.gatewayMu.Lock()
			g := n.gateway
			n.gatewayMu.Unlock()
			if g != nil && g.ep.ProxyLinkCount() == 0 {
				stale = true
			}
			// 长时间休眠或网络切换后，QUIC/TCP/WS 链路可能已静默失效：
			// 探测会持续记录 loss=1，但连接本身不会主动返回错误。连续三次
			// 观测到对 proxy 的全丢包时主动清理链路，让下面的 ensureLink
			// 以及 listener 的续租循环重新建立连接。
			if !stale && n.matrix != nil && proxyID != 0 && n.cfg.SelfNodeID != 0 &&
				time.Since(since) >= n.probeInt.Duration()+2*time.Second {
				if metrics, ok := n.matrix.Get(n.cfg.SelfNodeID, proxyID); ok && metrics.Loss >= 1 {
					unhealthy++
					if unhealthy >= 3 {
						stale = true
					}
				} else {
					unhealthy = 0
				}
			}
			if stale {
				n.clearLink(link)
				tracked = nil
				unhealthy = 0
				link = nil
			}
		}
		if link == nil && (n.gatewayEnabled() || n.nodeListenerActive()) {
			_ = n.ensureLink(n.runCtx)
		}
		select {
		case <-n.runCtx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// gatewayRunner 管理 embed 进程内的 gateway。它复用 SDK 与
// proxy 之间的同一条 EdgeLink，不再额外建立一条同 NodeID 的链路。
type gatewayRunner struct {
	ep *gateway.Engine
	wg sync.WaitGroup
}

func (n *Node) gatewayEnabled() bool {
	if len(n.cfg.InternalTraffic) > 0 {
		return true
	}
	for _, svc := range n.cfg.ExternalTraffic {
		if svc.EffectiveMode() == types.ServiceModeListen {
			return true
		}
	}
	return false
}

func listenServices(services []types.ServiceCapability) []types.ServiceCapability {
	out := make([]types.ServiceCapability, 0, len(services))
	for _, svc := range services {
		if svc.EffectiveMode() == types.ServiceModeListen {
			out = append(out, svc)
		}
	}
	return out
}

func (n *Node) startGateway() *gatewayRunner {
	n.gatewayMu.Lock()
	defer n.gatewayMu.Unlock()
	if n.gateway != nil {
		return n.gateway
	}
	var generator func(gateway.SessionIDInfo) uint64
	if n.cfg.SessionIDGenerator != nil {
		generator = func(info gateway.SessionIDInfo) uint64 {
			return n.cfg.SessionIDGenerator(SessionIDInfo{
				NodeID: info.NodeID, Protocol: info.Protocol, CapabilityID: info.CapabilityID,
				Port: info.Port, Remote: info.Remote, Time: info.Time,
			})
		}
	}
	ep := gateway.New(gateway.Config{
		NodeID:             n.cfg.SelfNodeID,
		Services:           listenServices(n.cfg.ExternalTraffic),
		EgressPolicy:       n.cfg.EgressPolicy,
		KV:                 n.kv,
		Prefix:             n.cfg.Prefix,
		ProbeInterval:      n.cfg.ProbeInterval,
		IngressHandler:     n.dispatchFrame,
		NodeCallHandler:    n.dispatchFrame,
		Telemetry:          n.cfg.Telemetry,
		SessionIDGenerator: generator,
		SessionStats:       n.sessionStats,
		OnNodeNotice: func() {
			if n.controlClient != nil {
				n.controlClient.Notify()
			}
		},
		TelemetryHandler: func(report *tunnel.TelemetryReport) {
			n.handleTelemetryReport(report)
		},
	})
	g := &gatewayRunner{ep: ep}
	n.gateway = g
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		_ = ep.Run(n.runCtx)
	}()
	return g
}

func (n *Node) handleTelemetryReport(report *tunnel.TelemetryReport) {
	if n.cfg.Telemetry == nil || report == nil || report.SessionID == 0 {
		return
	}
	n.cfg.Telemetry.MergeReport(sessiontelemetry.Report{
		SessionID: report.SessionID,
		Nodes:     append([]uint32(nil), report.Nodes...),
		ExternalLatency: sessiontelemetry.Histogram{
			Counts: append([]uint64(nil), report.ExternalLatency...),
		},
	})
}

func (n *Node) attachGateway(link transport.Multiplexed, proxyID uint32, addr string) {
	g := n.startGateway()
	g.ep.AttachEdge(n.runCtx, addr, proxyID, link)
}

func (n *Node) closeGateway() {
	n.gatewayMu.Lock()
	g := n.gateway
	n.gateway = nil
	n.gatewayMu.Unlock()
	if g != nil {
		g.wg.Wait()
	}
}

// publishTelemetry forwards finished per-session records to the manager. The
// node-side SQLite store remains authoritative; this is a best-effort index.
func telemetryReportURL(managerURL string) string {
	return strings.TrimRight(managerURL, "/") + "/cloudnet/node/api/v1/session-telemetry/report"
}

func (n *Node) publishTelemetry() {
	client := &http.Client{Timeout: 3 * time.Second}
	url := telemetryReportURL(n.cfg.ManagerURL)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-n.runCtx.Done():
			return
		case <-ticker.C:
		}
		recs, err := n.cfg.Telemetry.Pending(n.runCtx, 32)
		if err != nil {
			continue
		}
		for _, rec := range recs {
			if n.uploadTelemetryRecord(n.runCtx, client, url, rec) {
				_ = n.cfg.Telemetry.MarkPublished(n.runCtx, rec)
			}
		}
	}
}

// uploadTelemetryRecord posts one finished record as an API request envelope
// using the node API key. The response must be a valid success envelope before
// the record is considered published.
func (n *Node) uploadTelemetryRecord(ctx context.Context, client *http.Client, url string, rec sessiontelemetry.Record) bool {
	body, err := api.EncodeRequest(rec)
	if err != nil {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	if n.controlToken != "" {
		req.Header.Set("Authorization", "Bearer "+n.controlToken)
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return false
	}
	var ack struct {
		OK bool `json:"ok"`
	}
	if err := api.DecodeResponse(raw, &ack); err != nil {
		return false
	}
	return true
}
