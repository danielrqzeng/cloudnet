package mgr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/controlproto"
	"github.com/danielrqzeng/cloudnet/internal/controlredis"
	"github.com/danielrqzeng/cloudnet/internal/controlstore"
	"github.com/danielrqzeng/cloudnet/internal/drain"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

const (
	defaultControlSync = 10 * time.Second
	controlNodeTTL     = 45 * time.Second
)

type controlNodeKey struct{}

// SetNodeNotifier mounts the optional out-of-band wake-up transport (for
// example the manager's mesh client). Notices are hints only; the short sync
// loop remains authoritative.
func (s *Server) SetNodeNotifier(f func(uint32, string)) {
	s.notifyMu.Lock()
	s.nodeNotifier = f
	s.notifyMu.Unlock()
}

// notifyOnline sends a best-effort notice to every online node except the
// manager itself. It must never fail a control request.
func (s *Server) notifyOnline(ctx context.Context, reason string) {
	s.notifyMu.Lock()
	f := s.nodeNotifier
	s.notifyMu.Unlock()
	if f == nil || s.control == nil || s.controlRedis == nil {
		return
	}
	presence, err := s.controlRedis.ListPresence(ctx)
	if err != nil {
		return
	}
	nodes, err := s.control.Nodes(ctx)
	if err != nil {
		return
	}
	for _, n := range nodes {
		if n.Registration.Type == types.NodeTypeMgr || !presence[n.Registration.Index] {
			continue
		}
		f(n.Registration.Index, reason)
	}
}

// SetControl mounts the SQLite/Redis control plane used by nodes.
func (s *Server) SetControl(store *controlstore.Store, redis controlredis.Store, url string, syncInterval time.Duration) {
	if syncInterval <= 0 {
		syncInterval = defaultControlSync
	}
	s.control = store
	s.controlRedis = redis
	s.controlURL = strings.TrimRight(url, "/")
	s.controlSync = syncInterval
	if s.controlDrains == nil {
		s.controlDrains = make(map[uint32]drain.State)
	}
}

func (s *Server) nodeAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.control == nil {
			writeError(w, http.StatusServiceUnavailable, "control store not configured")
			return
		}
		token := bearerToken(r)
		if token == "" {
			writeError(w, http.StatusUnauthorized, "missing node token")
			return
		}
		node, err := s.control.AuthenticateToken(r.Context(), token)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "invalid node token")
			return
		}
		ctx := context.WithValue(r.Context(), controlNodeKey{}, node)
		next(w, r.WithContext(ctx))
	}
}

// controlPresence returns online node indexes from the ephemeral presence
// store. It is best-effort: pages still render registered nodes when Redis is
// unavailable.
func (s *Server) controlPresence(ctx context.Context) map[uint32]bool {
	if s.controlRedis == nil {
		return nil
	}
	presence, err := s.controlRedis.ListPresence(ctx)
	if err != nil {
		return nil
	}
	return presence
}

func controlNode(r *http.Request) controlstore.Node {
	node, _ := r.Context().Value(controlNodeKey{}).(controlstore.Node)
	return node
}

func (s *Server) controlDrainList() []controlproto.Draining {
	s.controlDrainMu.Lock()
	defer s.controlDrainMu.Unlock()
	out := make([]controlproto.Draining, 0, len(s.controlDrains))
	for _, d := range s.controlDrains {
		out = append(out, controlproto.Draining{NodeID: d.NodeID, CloseAt: d.CloseAt.Unix(), ExitAt: d.ExitAt.Unix()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out
}

func (s *Server) controlSetDrain(d drain.State) {
	s.controlDrainMu.Lock()
	defer s.controlDrainMu.Unlock()
	if s.controlDrains == nil {
		s.controlDrains = make(map[uint32]drain.State)
	}
	s.controlDrains[d.NodeID] = d
}

func (s *Server) controlDeleteDrain(nodeID uint32) {
	s.controlDrainMu.Lock()
	defer s.controlDrainMu.Unlock()
	delete(s.controlDrains, nodeID)
}

func (s *Server) controlTopology(ctx context.Context, clientVersion string) (*controlproto.TopologySnapshot, error) {
	if s.controlRedis == nil {
		return nil, errors.New("redis control store not configured")
	}
	presence, err := s.controlRedis.ListPresence(ctx)
	if err != nil {
		return nil, err
	}
	nodes, err := s.control.Nodes(ctx)
	if err != nil {
		return nil, err
	}
	snapshot := &controlproto.TopologySnapshot{}
	for _, n := range nodes {
		if presence[n.Registration.Index] {
			snapshot.Nodes = append(snapshot.Nodes, n.Registration)
		}
	}
	edges, err := s.controlRedis.ListEdges(ctx)
	if err != nil {
		return nil, err
	}
	online := make(map[uint32]bool, len(snapshot.Nodes))
	for _, n := range snapshot.Nodes {
		online[n.Index] = true
	}
	for _, e := range edges {
		if !online[e.From] || !online[e.To] {
			continue
		}
		snapshot.Edges = append(snapshot.Edges, controlproto.Edge{
			From: e.From, To: e.To, RTTms: e.RTTms, Loss: e.Loss,
			Jitter: e.Jitter, Cost: e.Cost, Updated: e.Updated,
		})
	}
	sort.Slice(snapshot.Nodes, func(i, j int) bool { return snapshot.Nodes[i].Index < snapshot.Nodes[j].Index })
	sort.Slice(snapshot.Edges, func(i, j int) bool {
		if snapshot.Edges[i].From != snapshot.Edges[j].From {
			return snapshot.Edges[i].From < snapshot.Edges[j].From
		}
		return snapshot.Edges[i].To < snapshot.Edges[j].To
	})
	raw, err := json.Marshal(struct {
		Nodes []any `json:"nodes"`
		Edges []any `json:"edges"`
	}{Nodes: nodeAny(snapshot.Nodes), Edges: edgeAny(snapshot.Edges)})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	snapshot.Version = hex.EncodeToString(sum[:8])
	if clientVersion == snapshot.Version {
		return nil, nil
	}
	return snapshot, nil
}

func nodeAny[T any](in []T) []any {
	out := make([]any, len(in))
	for i := range in {
		out[i] = in[i]
	}
	return out
}

func edgeAny(in []controlproto.Edge) []any {
	out := make([]any, len(in))
	for i := range in {
		out[i] = in[i]
	}
	return out
}

func (s *Server) nodeSync(w http.ResponseWriter, r *http.Request) {
	var req controlproto.SyncRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	node := controlNode(r)
	if req.Node != nil {
		reg := *req.Node
		if reg.ID != node.Registration.ID || reg.Index != node.Registration.Index || reg.Type != node.Registration.Type {
			writeError(w, http.StatusConflict, "node identity does not match token")
			return
		}
		if err := reg.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.control.UpsertNode(r.Context(), reg, ""); err != nil {
			if errors.Is(err, controlstore.ErrNodeClaimed) {
				writeError(w, http.StatusConflict, err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		updated, err := s.control.Node(r.Context(), reg.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		node = updated
	}
	if s.controlRedis == nil {
		writeError(w, http.StatusServiceUnavailable, "redis control store not configured")
		return
	}
	edgeTTL := 90 * time.Second
	if req.EdgeTTLSeconds > 0 {
		edgeTTL = time.Duration(req.EdgeTTLSeconds) * time.Second
	}
	if edgeTTL < 30*time.Second {
		edgeTTL = 30 * time.Second
	}
	if edgeTTL > 10*time.Minute {
		edgeTTL = 10 * time.Minute
	}
	if err := s.controlRedis.TouchPresence(r.Context(), node.Registration.Index, controlNodeTTL); err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	edges := make([]controlredis.Edge, 0, len(req.Edges))
	for _, e := range req.Edges {
		edges = append(edges, controlredis.Edge{
			From: node.Registration.Index, To: e.To, RTTms: e.RTTms,
			Loss: e.Loss, Jitter: e.Jitter, Cost: e.Cost, Updated: e.Updated,
		})
	}
	if err := s.controlRedis.ReplaceEdges(r.Context(), node.Registration.Index, edges, edgeTTL); err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	for _, ack := range req.Acks {
		if err := s.control.AckCommand(r.Context(), node.Registration.ID, ack.CommandID, ack.OK, ack.Result); err != nil && !errors.Is(err, controlstore.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	resp := controlproto.SyncResponse{
		ServerTime:       s.now().Unix(),
		SyncAfterSeconds: int(s.controlSync / time.Second),
		Draining:         s.controlDrainList(),
		Commands:         []controlproto.Command{},
	}
	configValues, configRev, err := s.control.Config(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if configRev != req.ConfigRevision {
		resp.Config = &controlproto.ConfigSnapshot{Revision: configRev, Values: configValues}
	}
	topology, err := s.controlTopology(r.Context(), req.TopologyVersion)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	resp.Topology = topology
	commands, err := s.control.ListCommands(r.Context(), node.Registration.ID, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, c := range commands {
		resp.Commands = append(resp.Commands, controlproto.Command{
			ID: c.ID, Seq: c.Seq, Kind: c.Kind, Params: c.Params,
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) nodeStats(w http.ResponseWriter, r *http.Request) {
	var req controlproto.StatsRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	node := controlNode(r)
	var traffic []controlstore.TrafficRow
	var stats []controlstore.SessionStatRow
	for _, row := range req.Rows {
		switch row.Kind {
		case "traffic":
			traffic = append(traffic, controlstore.TrafficRow{
				ID: row.ID, Bucket: row.Bucket, Direction: row.Direction,
				FromNode: row.FromNode, ToNode: row.ToNode,
				Packets: row.Packets, Bytes: row.Bytes,
			})
		case "session":
			stats = append(stats, controlstore.SessionStatRow{
				ID: row.ID, Bucket: row.Bucket, Type: row.Type,
				Created: row.Created, Closed: row.Closed,
				Packets: row.Packets, Bytes: row.Bytes,
			})
		default:
			writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown stat kind %q", row.Kind))
			return
		}
	}
	if len(traffic) > 0 {
		if err := s.control.IngestTraffic(r.Context(), node.Registration.ID, traffic); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if len(stats) > 0 {
		if err := s.control.IngestSessionStats(r.Context(), node.Registration.ID, stats); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, controlproto.StatsResponse{Accepted: len(req.Rows)})
}

// controlNodeID returns the token-authenticated node identity for telemetry
// ingestion, or ok=false when control plane auth is not enabled.
func (s *Server) controlNodeID(r *http.Request) (identity string, index uint32, ok bool) {
	if s.control == nil {
		return "", 0, false
	}
	token := bearerToken(r)
	if token == "" {
		return "", 0, true
	}
	node, err := s.control.AuthenticateToken(r.Context(), token)
	if err != nil {
		return "", 0, true
	}
	return node.Registration.ID, node.Registration.Index, false
}
