// Package controlclient implements the node side of the CloudNet control
// plane: short HTTP sync calls to the manager, a local durable stat outbox, and
// adapters that expose the synchronized state through the existing KV and
// registry interfaces. There is no Redis or external control-store dependency on nodes.
package controlclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
	"github.com/danielrqzeng/cloudnet/internal/controlproto"
	"github.com/danielrqzeng/cloudnet/internal/controlstore"
	"github.com/danielrqzeng/cloudnet/internal/model"
)

type Config struct {
	BaseURL      string
	Token        string
	Node         model.NodeRegistration
	SyncInterval time.Duration
	EdgeTTL      time.Duration
	HTTPClient   *http.Client
	Outbox       *controlstore.Store
}

type Client struct {
	cfg  Config
	http *http.Client
	wake chan struct{}

	mu              sync.Mutex
	localEdges      map[string]controlproto.Edge
	localPaths      map[string]string
	config          map[string]string
	configRevision  int64
	topology        model.EmbedTopologySnapshot
	hasTopology     bool
	topologyVersion string
	proxyPeers      []model.NodeRegistration
	draining        []controlproto.Draining
	acks            []controlproto.Ack
}

func New(cfg Config) *Client {
	if cfg.SyncInterval <= 0 {
		cfg.SyncInterval = 5 * time.Second
	}
	if cfg.EdgeTTL <= 0 {
		cfg.EdgeTTL = 90 * time.Second
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	c := &Client{
		cfg:        cfg,
		http:       cfg.HTTPClient,
		wake:       make(chan struct{}, 1),
		localEdges: make(map[string]controlproto.Edge),
		localPaths: make(map[string]string),
		config:     make(map[string]string),
	}
	if c.http == nil {
		c.http = &http.Client{Timeout: 15 * time.Second}
	}
	return c
}

// Notify asks Run to perform a sync as soon as possible. It never blocks and
// coalesces concurrent notices; a lost notice is harmless because polling
// still retries on schedule.
func (c *Client) Notify() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *Client) NodeID() uint32 { return c.cfg.Node.Index }

// Run performs sync calls until ctx is cancelled. A manager failure keeps the
// node running on its last cached state and retries with bounded backoff.
func (c *Client) Run(ctx context.Context) error {
	backoff := time.Second
	for {
		interval, err := c.syncOnce(ctx)
		if err == nil {
			backoff = time.Second
		} else if ctx.Err() != nil {
			return nil
		} else {
			interval = backoff
			if backoff < 10*time.Second {
				backoff *= 2
				if backoff > 10*time.Second {
					backoff = 10 * time.Second
				}
			}
		}
		if interval <= 0 {
			interval = c.cfg.SyncInterval
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-c.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (c *Client) syncOnce(ctx context.Context) (time.Duration, error) {
	c.mu.Lock()
	req := controlproto.SyncRequest{
		ConfigRevision: c.configRevision,
		State:          controlproto.State{},
		EdgeTTLSeconds: int(c.cfg.EdgeTTL / time.Second),
		Acks:           append([]controlproto.Ack(nil), c.acks...),
	}
	c.acks = nil
	n := c.cfg.Node
	req.Node = &n
	for _, e := range c.localEdges {
		req.Edges = append(req.Edges, e)
	}
	req.TopologyVersion = c.topologyVersion
	for _, d := range c.draining {
		if d.NodeID == c.cfg.Node.Index && time.Now().Unix() < d.ExitAt {
			req.State.Draining = true
		}
	}
	c.mu.Unlock()

	var resp controlproto.SyncResponse
	if err := c.post(ctx, "/cloudnet/node/api/v1/sync", req, &resp, 16<<20); err != nil {
		return 0, err
	}
	c.mu.Lock()
	if resp.Config != nil {
		c.config = make(map[string]string, len(resp.Config.Values))
		for k, v := range resp.Config.Values {
			c.config[k] = v
		}
		c.configRevision = resp.Config.Revision
	}
	if resp.Topology != nil {
		c.topology = *resp.Topology
		c.hasTopology = true
		c.topologyVersion = resp.Topology.Version
	}
	c.draining = append([]controlproto.Draining(nil), resp.Draining...)
	for _, cmd := range resp.Commands {
		// Drain and undrain are applied through the synchronized draining list.
		// Any other command is rejected until a node-side handler exists.
		ok := cmd.Kind == "drain" || cmd.Kind == "undrain"
		c.acks = append(c.acks, controlproto.Ack{CommandID: cmd.ID, OK: ok})
	}
	c.mu.Unlock()

	if c.cfg.Node.Type == "proxy" || c.cfg.Node.Type == "embed" {
		if err := c.fetchProxyPeers(ctx); err != nil {
			return 0, err
		}
	}

	if err := c.uploadStats(ctx); err != nil && ctx.Err() == nil {
		// Stats remain in the durable outbox and will be retried.
	}
	interval := c.cfg.SyncInterval
	if resp.SyncAfterSeconds > 0 {
		interval = time.Duration(resp.SyncAfterSeconds) * time.Second
	}
	return interval, nil
}

func (c *Client) uploadStats(ctx context.Context) error {
	if c.cfg.Outbox == nil {
		return nil
	}
	rows, err := c.cfg.Outbox.PendingStats(ctx, 500)
	if err != nil || len(rows) == 0 {
		return err
	}
	var accepted controlproto.StatsResponse
	if err := c.post(ctx, "/cloudnet/node/api/v1/stats", controlproto.StatsRequest{Rows: rows}, &accepted, 8<<20); err != nil {
		return err
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return c.cfg.Outbox.AckStats(ctx, ids)
}

type httpError struct {
	status int
	msg    string
}

func (e httpError) Error() string {
	if e.msg != "" {
		return fmt.Sprintf("control API %d: %s", e.status, e.msg)
	}
	return fmt.Sprintf("control API %d", e.status)
}

// post sends payload as an API request envelope to path and decodes the
// response envelope's data into dst. Non-2xx responses preserve the HTTP
// status and the server's envelope msg (falling back to the raw body).
func (c *Client) post(ctx context.Context, path string, payload, dst any, limit int64) error {
	encoded, err := api.EncodeRequest(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL+path, bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr *api.Error
		if decodeErr := api.DecodeResponse(body, nil); errors.As(decodeErr, &apiErr) && apiErr.Msg != "" {
			return httpError{status: resp.StatusCode, msg: apiErr.Msg}
		}
		return httpError{status: resp.StatusCode, msg: clipDiagnostic(body)}
	}
	if err := api.DecodeResponse(body, dst); err != nil {
		return fmt.Errorf("decode control API response: %w", err)
	}
	return nil
}

const maxDiagnosticBody = 4096

func clipDiagnostic(body []byte) string {
	text := strings.TrimSpace(string(body))
	if len(text) > maxDiagnosticBody {
		text = text[:maxDiagnosticBody] + "..."
	}
	return text
}

func (c *Client) Snapshot() model.EmbedTopologySnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.topology
}

func (c *Client) Nodes() []model.NodeRegistration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]model.NodeRegistration(nil), c.proxyPeers...)
}

// RefreshProxyPeers fetches the manager's current proxy candidate list now.
// Sync also refreshes it periodically for proxy and embed nodes.
func (c *Client) RefreshProxyPeers(ctx context.Context) error {
	return c.fetchProxyPeers(ctx)
}

func (c *Client) fetchProxyPeers(ctx context.Context) error {
	var out controlproto.ProxyPeersResponse
	if err := c.post(ctx, "/cloudnet/node/api/v1/proxy-peers", struct{}{}, &out, 16<<20); err != nil {
		return err
	}
	c.mu.Lock()
	c.proxyPeers = append([]model.NodeRegistration(nil), out.Nodes...)
	c.mu.Unlock()
	return nil
}

// EmbedList fetches the node directory and sanitized online topology from the
// manager.
func (c *Client) EmbedList(ctx context.Context) (*model.EmbedList, error) {
	var out model.EmbedList
	if err := c.post(ctx, "/cloudnet/node/api/v1/embeds/list", struct{}{}, &out, 16<<20); err != nil {
		return nil, err
	}
	if out.Embeds == nil {
		out.Embeds = []model.EmbedInfo{}
	}
	return &out, nil
}

func (c *Client) ConfigRevision() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.configRevision
}
