package mgr

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
)

// SetTelemetry mounts the mgr-side index of per-session direction records.
func (s *Server) SetTelemetry(store *sessiontelemetry.Store) {
	s.telemetryStore = store
}

type sessionSummary struct {
	SessionID     uint64   `json:"session_id,string"`
	Start         int64    `json:"start"`
	End           int64    `json:"end"`
	DurationMs    int64    `json:"duration_ms"`
	Protocol      string   `json:"protocol"`
	Remote        string   `json:"remote"`
	GatewayNodeID uint32   `json:"gateway_node_id"`
	TargetNodeID  uint32   `json:"target_node_id"`
	CapabilityID  string   `json:"capability_id"`
	Port          uint16   `json:"port"`
	Nodes         []uint32 `json:"nodes"`
	InPresent     bool     `json:"in_present"`
	OutPresent    bool     `json:"out_present"`
	InPackets     uint64   `json:"in_packets"`
	InBytes       uint64   `json:"in_bytes"`
	OutPackets    uint64   `json:"out_packets"`
	OutBytes      uint64   `json:"out_bytes"`
	RecordCount   int      `json:"record_count"`
}

type telemetryRecord struct {
	SessionID     uint64                           `json:"session_id,string"`
	NodeID        uint32                           `json:"node_id"`
	Direction     string                           `json:"direction"`
	GatewayNodeID uint32                           `json:"gateway_node_id"`
	TargetNodeID  uint32                           `json:"target_node_id"`
	Protocol      string                           `json:"protocol"`
	CapabilityID  string                           `json:"capability_id"`
	Port          uint16                           `json:"port"`
	Remote        string                           `json:"remote"`
	Start         int64                            `json:"start"`
	End           int64                            `json:"end"`
	DurationMs    int64                            `json:"duration_ms"`
	Nodes         []uint32                         `json:"nodes"`
	Packets       uint64                           `json:"packets"`
	Bytes         uint64                           `json:"bytes"`
	Latency       sessiontelemetry.Histogram       `json:"latency"`
	P50           float64                          `json:"p50"`
	P75           float64                          `json:"p75"`
	P90           float64                          `json:"p90"`
	P99           float64                          `json:"p99"`
	Samples       []sessiontelemetry.TrafficSample `json:"samples"`
	Revision      uint64                           `json:"revision"`
}

func reverseNodes(nodes []uint32) []uint32 {
	out := make([]uint32, len(nodes))
	for i := range nodes {
		out[i] = nodes[len(nodes)-1-i]
	}
	return out
}

func telemetryRecordFrom(r sessiontelemetry.Record) telemetryRecord {
	p50, p75, p90, p99 := r.Latency.Percentiles()
	samples := r.Samples
	if samples == nil {
		samples = []sessiontelemetry.TrafficSample{}
	}
	nodes := r.Nodes
	if nodes == nil {
		nodes = []uint32{}
	}
	return telemetryRecord{
		SessionID: r.SessionID, NodeID: r.NodeID, Direction: r.Direction,
		GatewayNodeID: r.GatewayNodeID, TargetNodeID: r.TargetNodeID,
		Protocol: r.Protocol, CapabilityID: r.CapabilityID, Port: r.Port, Remote: r.Remote,
		Start: r.Start, End: r.End, DurationMs: r.DurationMs(), Nodes: nodes,
		Packets: r.Packets, Bytes: r.Bytes, Latency: r.Latency,
		P50: p50, P75: p75, P90: p90, P99: p99,
		Samples: samples, Revision: r.Revision,
	}
}

func mergeSessionRecords(recs []sessiontelemetry.Record) (sessionSummary, bool) {
	var inRecs, outRecs []sessiontelemetry.Record
	for _, r := range recs {
		if r.End <= 0 {
			continue
		}
		switch r.Direction {
		case sessiontelemetry.DirectionIn:
			inRecs = append(inRecs, r)
		case sessiontelemetry.DirectionOut:
			outRecs = append(outRecs, r)
		}
	}
	if len(inRecs) == 0 && len(outRecs) == 0 {
		return sessionSummary{}, false
	}
	all := append(append([]sessiontelemetry.Record{}, inRecs...), outRecs...)
	start, end := all[0].Start, all[0].End
	for _, r := range all[1:] {
		if r.Start < start {
			start = r.Start
		}
		if r.End > end {
			end = r.End
		}
	}
	primary := all[0]
	if len(inRecs) > 0 {
		primary = inRecs[0]
	} else {
		primary = outRecs[0]
	}
	sort.Slice(inRecs, func(i, j int) bool { return inRecs[i].NodeID < inRecs[j].NodeID })
	sort.Slice(outRecs, func(i, j int) bool { return outRecs[i].NodeID < outRecs[j].NodeID })
	var inRecord, outRecord *sessiontelemetry.Record
	if len(inRecs) > 0 {
		inRecord = &inRecs[0]
	}
	if len(outRecs) > 0 {
		outRecord = &outRecs[0]
	}
	if inRecord != nil {
		primary = *inRecord
	}
	s := sessionSummary{
		SessionID: primary.SessionID, Start: start, End: end,
		DurationMs: (end - start) * 1000, Protocol: primary.Protocol, Remote: primary.Remote,
		GatewayNodeID: primary.GatewayNodeID, TargetNodeID: primary.TargetNodeID,
		CapabilityID: primary.CapabilityID, Port: primary.Port,
		RecordCount: len(all), InPresent: inRecord != nil, OutPresent: outRecord != nil,
	}
	if s.DurationMs < 0 {
		s.DurationMs = 0
	}
	if s.GatewayNodeID == 0 && outRecord != nil {
		s.GatewayNodeID = outRecord.GatewayNodeID
	}
	if s.TargetNodeID == 0 && outRecord != nil {
		s.TargetNodeID = outRecord.TargetNodeID
	}
	if s.Protocol == "" && outRecord != nil {
		s.Protocol = outRecord.Protocol
	}
	if s.Remote == "" && outRecord != nil {
		s.Remote = outRecord.Remote
	}
	if s.CapabilityID == "" && outRecord != nil {
		s.CapabilityID = outRecord.CapabilityID
	}
	if s.Port == 0 && outRecord != nil {
		s.Port = outRecord.Port
	}
	if inRecord != nil {
		s.InPackets, s.InBytes = inRecord.Packets, inRecord.Bytes
		s.Nodes = append([]uint32(nil), inRecord.Nodes...)
	} else if outRecord != nil {
		s.OutPackets, s.OutBytes = outRecord.Packets, outRecord.Bytes
		s.Nodes = reverseNodes(outRecord.Nodes)
	}
	if outRecord != nil {
		s.OutPackets, s.OutBytes = outRecord.Packets, outRecord.Bytes
	}
	if s.Nodes == nil {
		s.Nodes = []uint32{}
	}
	return s, true
}

// reportTelemetry ingests one session direction record from an authenticated
// node. The record's node_id must match the node that owns the API key; it is
// never trusted from the body.
func (s *Server) reportTelemetry(w http.ResponseWriter, r *http.Request) {
	node := controlNode(r)
	if s.telemetryStore == nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "telemetry store is not configured")
		return
	}
	var rec sessiontelemetry.Record
	if !s.readAPIWithLimit(w, r, &rec, 4<<20) {
		return
	}
	if rec.NodeID != node.Registration.Index {
		s.apiError(w, r, http.StatusBadRequest, fmt.Sprintf("node_id %d does not match authenticated node %d", rec.NodeID, node.Registration.Index))
		return
	}
	if rec.SessionID == 0 || rec.NodeID == 0 || !sessiontelemetry.ValidDirection(rec.Direction) || rec.End <= 0 {
		s.apiError(w, r, http.StatusBadRequest, "session_id, node_id, direction and finished end are required")
		return
	}
	if err := s.telemetryStore.Put(r.Context(), rec); err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	s.apiData(w, r, map[string]any{"ok": true})
}

type telemetryQuery struct {
	Node     textParam `json:"node"`
	Q        string    `json:"q"`
	Protocol string    `json:"protocol"`
	Since    textParam `json:"since"`
	Until    textParam `json:"until"`
	Limit    textParam `json:"limit"`
	Timezone string    `json:"timezone"`
}

func (s *Server) telemetry(w http.ResponseWriter, r *http.Request) {
	var in telemetryQuery
	if !s.readAPI(w, r, &in) {
		return
	}
	if s.telemetryStore == nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "telemetry store is not configured")
		return
	}
	limit := 10
	if raw := string(in.Limit); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	all, err := s.telemetryStore.ListAll(r.Context())
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	grouped := map[uint64][]sessiontelemetry.Record{}
	for _, rec := range all {
		if rec.End <= 0 || !sessiontelemetry.ValidDirection(rec.Direction) {
			continue
		}
		grouped[rec.SessionID] = append(grouped[rec.SessionID], rec)
	}
	var node uint32
	if raw := string(in.Node); raw != "" {
		if n, err := strconv.ParseUint(raw, 10, 32); err == nil {
			node = uint32(n)
		}
	}
	q := strings.ToLower(strings.TrimSpace(in.Q))
	protocol := strings.ToLower(strings.TrimSpace(in.Protocol))
	var since, until int64
	if raw := string(in.Since); raw != "" {
		since, _ = strconv.ParseInt(raw, 10, 64)
	}
	if raw := string(in.Until); raw != "" {
		until, _ = strconv.ParseInt(raw, 10, 64)
	}
	sessions := make([]sessionSummary, 0, len(grouped))
	for _, recs := range grouped {
		summary, ok := mergeSessionRecords(recs)
		if !ok {
			continue
		}
		if node != 0 && !sessionHasNode(recs, node) {
			continue
		}
		if since != 0 && summary.Start < since {
			continue
		}
		if until != 0 && summary.Start >= until {
			continue
		}
		if protocol != "" && strings.ToLower(summary.Protocol) != protocol {
			continue
		}
		if q != "" {
			id := strconv.FormatUint(summary.SessionID, 10)
			if !strings.HasPrefix(id, q) && !strings.Contains(strings.ToLower(summary.Protocol), q) {
				continue
			}
		}
		sessions = append(sessions, summary)
	}
	sort.Slice(sessions, func(i, j int) bool {
		if sessions[i].Start != sessions[j].Start {
			return sessions[i].Start > sessions[j].Start
		}
		return sessions[i].SessionID > sessions[j].SessionID
	})
	if len(sessions) > limit {
		sessions = sessions[:limit]
	}
	_, tzName := timezoneFromName(r, in.Timezone)
	s.apiData(w, r, map[string]any{"timezone": tzName, "sessions": sessions})
}

func sessionHasNode(recs []sessiontelemetry.Record, node uint32) bool {
	for _, r := range recs {
		if r.NodeID == node || r.GatewayNodeID == node || r.TargetNodeID == node {
			return true
		}
	}
	return false
}

func (s *Server) telemetryDetail(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SessionID textParam `json:"session_id"`
	}
	if !s.readAPI(w, r, &in) {
		return
	}
	if s.telemetryStore == nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "telemetry store is not configured")
		return
	}
	id, err := strconv.ParseUint(string(in.SessionID), 10, 64)
	if err != nil {
		s.apiError(w, r, http.StatusBadRequest, "invalid session id")
		return
	}
	recs, err := s.telemetryStore.Find(r.Context(), id)
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	if len(recs) == 0 {
		s.apiError(w, r, http.StatusNotFound, "session not found")
		return
	}
	sort.Slice(recs, func(i, j int) bool {
		if recs[i].Direction != recs[j].Direction {
			return recs[i].Direction == sessiontelemetry.DirectionIn
		}
		return recs[i].NodeID < recs[j].NodeID
	})
	summary, ok := mergeSessionRecords(recs)
	if !ok {
		s.apiError(w, r, http.StatusNotFound, "session not found")
		return
	}
	rows := make([]telemetryRecord, 0, len(recs))
	for _, rec := range recs {
		if rec.End > 0 {
			rows = append(rows, telemetryRecordFrom(rec))
		}
	}
	s.apiData(w, r, map[string]any{"session": summary, "records": rows})
}

// timezoneFromRequestName keeps telemetry JSON consistent with other APIs.
func timezoneFromRequestName(r *http.Request) string {
	_, name := timezoneFromRequest(r)
	return name
}
