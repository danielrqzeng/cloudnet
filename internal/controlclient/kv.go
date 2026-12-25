package controlclient

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/controlproto"
	"github.com/danielrqzeng/cloudnet/internal/drain"
)

var _ configstore.KV = (*Client)(nil)

var statSeq atomic.Uint64

func statID(prefix string) string {
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano(), statSeq.Add(1))
}

func tailAfter(key, marker string) ([]string, bool) {
	i := strings.Index(key, marker)
	if i < 0 {
		return nil, false
	}
	rest := key[i+len(marker):]
	if rest == "" {
		return nil, false
	}
	return strings.Split(rest, "/"), true
}

func (c *Client) Put(_ context.Context, key, value string) error {
	switch {
	case strings.Contains(key, "/topology/matrix/"):
		parts, ok := tailAfter(key, "/topology/matrix/")
		if !ok || len(parts) < 2 {
			return fmt.Errorf("invalid topology key %q", key)
		}
		to, err := strconv.ParseUint(parts[len(parts)-1], 10, 32)
		if err != nil {
			return fmt.Errorf("invalid topology key %q", key)
		}
		var e controlproto.Edge
		if err := json.Unmarshal([]byte(value), &e); err != nil {
			return err
		}
		e.From = c.cfg.Node.Index
		e.To = uint32(to)
		if e.Updated == 0 {
			e.Updated = time.Now().UnixNano()
		}
		c.mu.Lock()
		c.localEdges[fmt.Sprintf("%d/%d", e.From, e.To)] = e
		c.mu.Unlock()
		return nil
	case strings.Contains(key, "/topology/paths/"):
		c.mu.Lock()
		c.localPaths[key] = value
		c.mu.Unlock()
		return nil
	case strings.Contains(key, "/traffic/"):
		parts, ok := tailAfter(key, "/traffic/")
		if !ok || len(parts) != 5 {
			return fmt.Errorf("invalid traffic key %q", key)
		}
		bucket, err1 := strconv.ParseInt(parts[1], 10, 64)
		from, err2 := strconv.ParseUint(parts[3], 10, 32)
		to, err3 := strconv.ParseUint(parts[4], 10, 32)
		if err1 != nil || err2 != nil || err3 != nil {
			return fmt.Errorf("invalid traffic key %q", key)
		}
		var v struct {
			Packets uint64 `json:"packets"`
			Bytes   uint64 `json:"bytes"`
		}
		if err := json.Unmarshal([]byte(value), &v); err != nil {
			return err
		}
		if c.cfg.Outbox == nil {
			return fmt.Errorf("control outbox is not configured")
		}
		return c.cfg.Outbox.EnqueueStat(context.Background(), controlproto.StatRow{
			ID:        statID(key),
			Kind:      "traffic",
			Bucket:    bucket,
			Direction: parts[2],
			FromNode:  uint32(from),
			ToNode:    uint32(to),
			Packets:   v.Packets,
			Bytes:     v.Bytes,
		})
	case strings.Contains(key, "/stat/"):
		parts, ok := tailAfter(key, "/stat/")
		if !ok || len(parts) != 3 {
			return fmt.Errorf("invalid session stat key %q", key)
		}
		bucket, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			return fmt.Errorf("invalid session stat key %q", key)
		}
		row := controlproto.StatRow{ID: statID(key), Kind: "session", Bucket: bucket, Type: parts[2]}
		switch parts[2] {
		case "session":
			var v struct {
				Created uint64 `json:"created"`
				Closed  uint64 `json:"closed"`
			}
			if err := json.Unmarshal([]byte(value), &v); err != nil {
				return err
			}
			row.Created, row.Closed = v.Created, v.Closed
		case "self", "external":
			var v struct {
				Packets uint64 `json:"packets"`
				Bytes   uint64 `json:"bytes"`
			}
			if err := json.Unmarshal([]byte(value), &v); err != nil {
				return err
			}
			row.Packets, row.Bytes = v.Packets, v.Bytes
		default:
			return fmt.Errorf("invalid session stat type %q", parts[2])
		}
		if c.cfg.Outbox == nil {
			return fmt.Errorf("control outbox is not configured")
		}
		return c.cfg.Outbox.EnqueueStat(context.Background(), row)
	default:
		// Manager-owned keys (config, drain) are read-only on nodes.
		return nil
	}
}

func (c *Client) Get(_ context.Context, key string) (string, bool, error) {
	switch {
	case strings.Contains(key, "/config/"):
		parts, ok := tailAfter(key, "/config/")
		if !ok {
			return "", false, nil
		}
		name := strings.Join(parts, "/")
		c.mu.Lock()
		v, exists := c.config[name]
		c.mu.Unlock()
		return v, exists, nil
	case strings.Contains(key, "/drain/"):
		parts, ok := tailAfter(key, "/drain/")
		if !ok || len(parts) == 0 {
			return "", false, nil
		}
		idx, err := strconv.ParseUint(parts[len(parts)-1], 10, 32)
		if err != nil {
			return "", false, nil
		}
		return c.drainValue(uint32(idx))
	case strings.Contains(key, "/topology/matrix/"):
		parts, ok := tailAfter(key, "/topology/matrix/")
		if !ok || len(parts) < 2 {
			return "", false, nil
		}
		from, err1 := strconv.ParseUint(parts[len(parts)-2], 10, 32)
		to, err2 := strconv.ParseUint(parts[len(parts)-1], 10, 32)
		if err1 != nil || err2 != nil {
			return "", false, nil
		}
		c.mu.Lock()
		e, ok := c.localEdges[fmt.Sprintf("%d/%d", from, to)]
		c.mu.Unlock()
		if !ok {
			return "", false, nil
		}
		raw, _ := json.Marshal(e)
		return string(raw), true, nil
	case strings.Contains(key, "/topology/paths/"):
		c.mu.Lock()
		v, ok := c.localPaths[key]
		c.mu.Unlock()
		return v, ok, nil
	default:
		return "", false, nil
	}
}

func (c *Client) drainValue(index uint32) (string, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, d := range c.draining {
		if d.NodeID != index {
			continue
		}
		closeAt := time.Unix(d.CloseAt, 0).UTC()
		exitAt := time.Unix(d.ExitAt, 0).UTC()
		started := closeAt.Add(-5 * time.Minute)
		state := drain.State{
			Version:      1,
			NodeID:       d.NodeID,
			StartedAt:    started,
			GraceSeconds: 300,
			CloseAt:      closeAt,
			ExitAt:       exitAt,
			RequestID:    fmt.Sprintf("sync-%d", d.NodeID),
		}
		raw, _ := json.Marshal(state)
		return string(raw), true, nil
	}
	return "", false, nil
}

func (c *Client) Delete(_ context.Context, key string) error {
	switch {
	case strings.Contains(key, "/topology/matrix/"):
		parts, ok := tailAfter(key, "/topology/matrix/")
		if ok && len(parts) >= 2 {
			c.mu.Lock()
			delete(c.localEdges, fmt.Sprintf("%s/%s", parts[len(parts)-2], parts[len(parts)-1]))
			c.mu.Unlock()
		}
	case strings.Contains(key, "/topology/paths/"):
		c.mu.Lock()
		delete(c.localPaths, key)
		c.mu.Unlock()
	}
	return nil
}

func (c *Client) List(_ context.Context, prefix string) (map[string]string, error) {
	out := make(map[string]string)
	switch {
	case strings.Contains(prefix, "/topology/matrix"):
		base := strings.TrimRight(prefix, "/") + "/"
		c.mu.Lock()
		edges := make(map[string]controlproto.Edge)
		for _, e := range c.topology.Edges {
			edges[fmt.Sprintf("%d/%d", e.From, e.To)] = controlproto.Edge{
				From: e.From, To: e.To, RTTms: e.RTTms, Loss: e.Loss,
				Jitter: e.Jitter, Cost: e.Cost, Updated: e.Updated,
			}
		}
		for k, e := range c.localEdges {
			edges[k] = e
		}
		c.mu.Unlock()
		now := time.Now().UnixNano()
		for k, e := range edges {
			e.Updated = now
			raw, _ := json.Marshal(e)
			out[base+k] = string(raw)
		}
	case strings.Contains(prefix, "/topology/paths"):
		c.mu.Lock()
		for k, v := range c.localPaths {
			out[k] = v
		}
		c.mu.Unlock()
	case strings.Contains(prefix, "/config"):
		base := strings.TrimRight(prefix, "/") + "/"
		c.mu.Lock()
		for k, v := range c.config {
			out[base+k] = v
		}
		c.mu.Unlock()
	case strings.Contains(prefix, "/drain"):
		base := strings.TrimRight(prefix, "/") + "/"
		c.mu.Lock()
		drains := append([]controlproto.Draining(nil), c.draining...)
		c.mu.Unlock()
		for _, d := range drains {
			raw, ok, _ := c.drainValue(d.NodeID)
			if ok {
				out[fmt.Sprintf("%s%d", base, d.NodeID)] = raw
			}
		}
	}
	return out, nil
}

// Watch polls the synchronized cache. Config and drain changes arrive through
// the short sync loop, so a local poll is enough and keeps the KV contract.
func (c *Client) Watch(ctx context.Context, key string) (<-chan string, error) {
	ch := make(chan string, 1)
	go func() {
		defer close(ch)
		var last string
		haveLast := false
		emit := func() {
			v, ok, err := c.Get(ctx, key)
			if err != nil {
				return
			}
			if !ok {
				v = ""
			}
			if haveLast && v == last {
				return
			}
			last, haveLast = v, true
			select {
			case ch <- v:
			case <-ctx.Done():
			}
		}
		emit()
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				emit()
			}
		}
	}()
	return ch, nil
}
