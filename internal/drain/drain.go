// Package drain implements the node drain state shared by proxies,
// gateway embeds and mgr.
//
// A drain request is stored in the config store rather than in the node
// registration record: the registration is owned by the node agent and is
// kept alive by a control-store record, while a drain must survive a node restart and
// is executable by the node itself.
package drain

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// State is the persisted drain request.
type State struct {
	Version      int       `json:"version"`
	NodeID       uint32    `json:"node_id"`
	StartedAt    time.Time `json:"started_at"`
	GraceSeconds int       `json:"grace_seconds"`
	CloseAt      time.Time `json:"close_at"`
	ExitAt       time.Time `json:"exit_at"`
	RequestID    string    `json:"request_id"`
}

// Validate checks the fields used by the node-side scheduler.
func (s State) Validate() error {
	if s.NodeID == 0 {
		return fmt.Errorf("drain node_id is required")
	}
	if s.StartedAt.IsZero() {
		return fmt.Errorf("drain started_at is required")
	}
	if s.GraceSeconds <= 0 {
		return fmt.Errorf("drain grace_seconds must be positive")
	}
	if !s.ExitAt.After(s.CloseAt) {
		return fmt.Errorf("drain exit_at must be after close_at")
	}
	return nil
}

// Key returns the config-store key for a node index.
func Key(prefix string, index uint32) string {
	if prefix == "" {
		prefix = types.DefaultPrefix
	}
	return fmt.Sprintf("%s/drain/%d", strings.TrimRight(prefix, "/"), index)
}

// Prefix returns the drain key prefix.
func Prefix(prefix string) string {
	if prefix == "" {
		prefix = types.DefaultPrefix
	}
	return strings.TrimRight(prefix, "/") + "/drain/"
}

// Put writes a drain request.
func Put(ctx context.Context, kv configstore.KV, prefix string, state State) error {
	if err := state.Validate(); err != nil {
		return err
	}
	b, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return kv.Put(ctx, Key(prefix, state.NodeID), string(b))
}

// Delete removes a drain request.
func Delete(ctx context.Context, kv configstore.KV, prefix string, index uint32) error {
	return kv.Delete(ctx, Key(prefix, index))
}

// Get reads one drain request. The second return value is false when the
// key does not exist.
func Get(ctx context.Context, kv configstore.KV, prefix string, index uint32) (State, bool, error) {
	raw, ok, err := kv.Get(ctx, Key(prefix, index))
	if err != nil || !ok || raw == "" {
		return State{}, false, err
	}
	var state State
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return State{}, false, fmt.Errorf("parse drain %d: %w", index, err)
	}
	return state, true, nil
}

// Load reads all drain requests below the prefix.
func Load(ctx context.Context, kv configstore.KV, prefix string) (map[uint32]State, error) {
	raw, err := kv.List(ctx, Prefix(prefix))
	if err != nil {
		return nil, err
	}
	out := make(map[uint32]State, len(raw))
	for key, value := range raw {
		if value == "" {
			continue
		}
		index, err := strconv.ParseUint(path.Base(key), 10, 32)
		if err != nil {
			continue
		}
		var state State
		if err := json.Unmarshal([]byte(value), &state); err != nil {
			continue
		}
		if state.NodeID == 0 {
			state.NodeID = uint32(index)
		}
		out[uint32(index)] = state
	}
	return out, nil
}

// Watcher polls the drain prefix and calls onChange whenever the snapshot
// changes. The config-store interface does not expose prefix watches, so a
// one-second poll is used; drain is a control-plane action, not a data path.
type Watcher struct {
	kv       configstore.KV
	prefix   string
	interval time.Duration
	onChange func(map[uint32]State)
	last     map[uint32]State
}

// NewWatcher creates a drain watcher.
func NewWatcher(kv configstore.KV, prefix string, interval time.Duration, onChange func(map[uint32]State)) *Watcher {
	if interval <= 0 {
		interval = time.Second
	}
	return &Watcher{kv: kv, prefix: prefix, interval: interval, onChange: onChange}
}

// Run blocks until ctx is cancelled.
func (w *Watcher) Run(ctx context.Context) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	w.refresh(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.refresh(ctx)
		}
	}
}

func (w *Watcher) refresh(ctx context.Context) {
	states, err := Load(ctx, w.kv, w.prefix)
	if err != nil {
		return
	}
	if sameStates(w.last, states) {
		return
	}
	w.last = states
	if w.onChange != nil {
		w.onChange(states)
	}
}

func sameStates(a, b map[uint32]State) bool {
	if len(a) != len(b) {
		return false
	}
	for k, av := range a {
		bv, ok := b[k]
		if !ok || av != bv {
			return false
		}
	}
	return true
}

// Runner executes the close/exit schedule for one node. Close is invoked at
// CloseAt and Exit at ExitAt; both callbacks are idempotent from the caller's
// point of view.
type Runner struct {
	state   State
	onClose func()
	onExit  func()
}

// NewRunner creates a scheduler for a drain state.
func NewRunner(state State, onClose, onExit func()) *Runner {
	return &Runner{state: state, onClose: onClose, onExit: onExit}
}

// Run blocks until ExitAt or ctx cancellation. CloseAt may already be in the
// past, in which case OnClose runs immediately.
func (r *Runner) Run(ctx context.Context) {
	if r.state.CloseAt.After(time.Now()) {
		if !waitUntil(ctx, r.state.CloseAt) {
			return
		}
	}
	if r.onClose != nil {
		r.onClose()
	}
	if r.state.ExitAt.After(time.Now()) {
		if !waitUntil(ctx, r.state.ExitAt) {
			return
		}
	}
	if r.onExit != nil {
		r.onExit()
	}
}

func waitUntil(ctx context.Context, at time.Time) bool {
	d := time.Until(at)
	if d <= 0 {
		return true
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// StatesByNode is a stable helper for tests and callers that need sorted IDs.
func StatesByNode(states map[uint32]State) []uint32 {
	out := make([]uint32, 0, len(states))
	for id := range states {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
