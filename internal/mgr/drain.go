package mgr

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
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
	GraceSeconds int `json:"grace_seconds"`
}

func (s *Server) drainNode(w http.ResponseWriter, r *http.Request) {
	if s.drainKV == nil {
		writeError(w, http.StatusServiceUnavailable, "drain store is not configured")
		return
	}
	n, ok := s.nodeByPath(r.Context(), r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "node not found")
		return
	}
	var req drainRequest
	if r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req)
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
		writeError(w, http.StatusBadRequest, "grace_seconds must be between 30 and 86400")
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
	if err := drain.Put(r.Context(), s.drainKV, s.drainPrefix, state); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) undrainNode(w http.ResponseWriter, r *http.Request) {
	if s.drainKV == nil {
		writeError(w, http.StatusServiceUnavailable, "drain store is not configured")
		return
	}
	n, ok := s.nodeByPath(r.Context(), r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "node not found")
		return
	}
	if state, ok, err := drain.Get(r.Context(), s.drainKV, s.drainPrefix, n.Index); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	} else if ok && !time.Now().UTC().Before(state.CloseAt) {
		writeError(w, http.StatusConflict, "drain close has already started; restart the process instead")
		return
	}
	if err := drain.Delete(r.Context(), s.drainKV, s.drainPrefix, n.Index); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"node_id": n.ID, "index": n.Index, "draining": false})
}

func (s *Server) getDrain(w http.ResponseWriter, r *http.Request) {
	if s.drainKV == nil {
		writeError(w, http.StatusServiceUnavailable, "drain store is not configured")
		return
	}
	n, ok := s.nodeByPath(r.Context(), r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "node not found")
		return
	}
	state, ok, err := drain.Get(r.Context(), s.drainKV, s.drainPrefix, n.Index)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"node_id": n.ID, "index": n.Index, "draining": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id":              n.ID,
		"index":                n.Index,
		"draining":             true,
		"state":                state,
		"remain_close_seconds": remaining(state.CloseAt),
		"remain_exit_seconds":  remaining(state.ExitAt),
	})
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
