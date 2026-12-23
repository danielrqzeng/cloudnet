// Package controlclient implements the node side of the CloudNet control
// plane: short HTTP sync calls to the manager, a local durable stat outbox, and
// adapters that expose the synchronized state through the existing KV and
// registry interfaces. There is no Redis or external control-store dependency on nodes.
package controlclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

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
	topology        controlproto.TopologySnapshot
	hasTopology     bool
	topologyVersion string
	draining        []controlproto.Draining
	nodeSent        bool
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
	if !c.nodeSent {
		n := c.cfg.Node
		req.Node = &n
	}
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

	body, err := c.post(ctx, "/api/v1/node/sync", req, 16<<20)
	if err != nil {
		var he httpError
		if errors.As(err, &he) && he.status == http.StatusUnauthorized {
			return 0, err
		}
		return 0, err
	}
	var resp controlproto.SyncResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return 0, fmt.Errorf("decode sync response: %w", err)
	}
	c.mu.Lock()
	c.nodeSent = true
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
	body, err := json.Marshal(controlproto.StatsRequest{Rows: rows})
	if err != nil {
		return err
	}
	resp, err := c.post(ctx, "/api/v1/node/stats", json.RawMessage(body), 8<<20)
	if err != nil {
		return err
	}
	var accepted controlproto.StatsResponse
	if err := json.Unmarshal(resp, &accepted); err != nil {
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
	body   string
}

func (e httpError) Error() string { return fmt.Sprintf("control API %d: %s", e.status, e.body) }

func (c *Client) post(ctx context.Context, path string, payload any, limit int64) ([]byte, error) {
	var reader io.Reader
	switch v := payload.(type) {
	case json.RawMessage:
		reader = bytes.NewReader(v)
	default:
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, httpError{status: resp.StatusCode, body: strings.TrimSpace(string(body))}
	}
	return body, nil
}

func (c *Client) Snapshot() controlproto.TopologySnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.topology
}

func (c *Client) Nodes() []model.NodeRegistration {
	s := c.Snapshot()
	return append([]model.NodeRegistration(nil), s.Nodes...)
}

func (c *Client) ConfigRevision() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.configRevision
}
