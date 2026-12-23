package mgr

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/drain"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// SetDrain mounts the drain state store. Drain requests live at
// {prefix}/drain/{index}.
func (s *Server) SetDrain(kv configstore.KV, prefix string) {
	s.drainKV = kv
	s.drainPrefix = prefix
}

type drainRequest struct {
	Node         string `json:"node"`
	GraceSeconds int    `json:"grace_seconds"`
}

func (s *Server) drainNode(w http.ResponseWriter, r *http.Request) {
	var req drainRequest
	if !s.readAPI(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Node) == "" {
		s.apiError(w, r, http.StatusBadRequest, "node is required")
		return
	}
	if s.drainKV == nil && s.control == nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "drain store is not configured")
		return
	}
	n, ok := s.nodeByPath(r.Context(), req.Node)
	if !ok {
		s.apiError(w, r, http.StatusNotFound, "node not found")
		return
	}
	grace := req.GraceSeconds
	if grace == 0 {
		grace = 300
		if s.config != nil {
			grace = s.config.Int(r.Context(), types.ConfigDrainDefaultSecond, 300)
		}
		if grace < 30 || grace > 24*60*60 {
			grace = 300
		}
	}
	if grace < 30 || grace > 24*60*60 {
		s.apiError(w, r, http.StatusBadRequest, "grace_seconds must be between 30 and 86400")
		return
	}
	now := time.Now().UTC()
	state := drain.State{
		Version:      1,
		NodeID:       n.Index,
		StartedAt:    now,
		GraceSeconds: grace,
		CloseAt:      now.Add(time.Duration(grace) * time.Second),
		ExitAt:       now.Add(2 * time.Duration(grace) * time.Second),
		RequestID:    fmt.Sprintf("dr-%d-%d", n.Index, now.UnixNano()),
	}
	if s.control != nil {
		if _, err := s.control.CreateCommand(r.Context(), n.ID, "drain", state, state.ExitAt.Unix()); err != nil {
			s.apiError(w, r, http.StatusInternalServerError, err.Error())
			return
		}
		s.controlSetDrain(state)
		s.notifyOnline(r.Context(), "drain")
		s.apiData(w, r, state)
		return
	}
	if err := drain.Put(r.Context(), s.drainKV, s.drainPrefix, state); err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	s.apiData(w, r, state)
}

func (s *Server) undrainNode(w http.ResponseWriter, r *http.Request) {
	var in nodeRequest
	if !s.readAPI(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Node) == "" {
		s.apiError(w, r, http.StatusBadRequest, "node is required")
		return
	}
	if s.drainKV == nil && s.control == nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "drain store is not configured")
		return
	}
	n, ok := s.nodeByPath(r.Context(), in.Node)
	if !ok {
		s.apiError(w, r, http.StatusNotFound, "node not found")
		return
	}
	if s.control != nil {
		state, ok := s.controlDrain(r.Context(), n.Index)
		if ok && !time.Now().UTC().Before(state.CloseAt) {
			s.apiError(w, r, http.StatusConflict, "drain close has already started; restart the process instead")
			return
		}
		if _, err := s.control.CreateCommand(r.Context(), n.ID, "undrain", map[string]any{}, time.Now().Add(24*time.Hour).Unix()); err != nil {
			s.apiError(w, r, http.StatusInternalServerError, err.Error())
			return
		}
		s.controlDeleteDrain(n.Index)
		s.notifyOnline(r.Context(), "drain")
		s.apiData(w, r, map[string]any{"node_id": n.ID, "index": n.Index, "draining": false})
		return
	}
	if state, ok, err := drain.Get(r.Context(), s.drainKV, s.drainPrefix, n.Index); err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	} else if ok && !time.Now().UTC().Before(state.CloseAt) {
		s.apiError(w, r, http.StatusConflict, "drain close has already started; restart the process instead")
		return
	}
	if err := drain.Delete(r.Context(), s.drainKV, s.drainPrefix, n.Index); err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	s.apiData(w, r, map[string]any{"node_id": n.ID, "index": n.Index, "draining": false})
}

func (s *Server) getDrain(w http.ResponseWriter, r *http.Request) {
	var in nodeRequest
	if !s.readAPI(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Node) == "" {
		s.apiError(w, r, http.StatusBadRequest, "node is required")
		return
	}
	if s.drainKV == nil && s.control == nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "drain store is not configured")
		return
	}
	n, ok := s.nodeByPath(r.Context(), in.Node)
	if !ok {
		s.apiError(w, r, http.StatusNotFound, "node not found")
		return
	}
	var state drain.State
	var present bool
	var err error
	if s.control != nil {
		state, present = s.controlDrain(r.Context(), n.Index)
	} else {
		state, present, err = drain.Get(r.Context(), s.drainKV, s.drainPrefix, n.Index)
	}
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	if !present {
		s.apiData(w, r, map[string]any{"node_id": n.ID, "index": n.Index, "draining": false})
		return
	}
	s.apiData(w, r, map[string]any{
		"node_id":              n.ID,
		"index":                n.Index,
		"draining":             true,
		"state":                state,
		"remain_close_seconds": remaining(state.CloseAt),
		"remain_exit_seconds":  remaining(state.ExitAt),
	})
}

func (s *Server) controlDrain(_ context.Context, nodeID uint32) (drain.State, bool) {
	s.controlDrainMu.Lock()
	defer s.controlDrainMu.Unlock()
	state, ok := s.controlDrains[nodeID]
	return state, ok
}

func remaining(at time.Time) int {
	d := time.Until(at)
	if d <= 0 {
		return 0
	}
	return int(d.Seconds())
}

// IndexFromPath parses an optional numeric path segment.
func IndexFromPath(raw string) (uint32, bool) {
	v, err := strconv.ParseUint(raw, 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(v), true
}

func (s *Server) nodeByPath(ctx context.Context, raw string) (model.NodeRegistration, bool) {
	if n, err := s.store.GetNode(ctx, raw); err == nil {
		return n, true
	}
	index, err := strconv.ParseUint(raw, 10, 32)
	if err != nil {
		return model.NodeRegistration{}, false
	}
	nodes, err := s.store.ListNodes(ctx, nil)
	if err != nil {
		return model.NodeRegistration{}, false
	}
	for _, n := range nodes {
		if n.Index == uint32(index) {
			return n, true
		}
	}
	return model.NodeRegistration{}, false
}
