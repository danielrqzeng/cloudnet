package mgr

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// trafficFlowSide is one neighbor on the left (ingress) or right
// (egress) side of the node-centered flow view.
type trafficFlowSide struct {
	Neighbor uint32 `json:"neighbor"`
	Label    string `json:"label"`
	Type     string `json:"type"`
	Bytes    uint64 `json:"bytes"`
	Packets  uint64 `json:"packets"`
}

type trafficFlowResponse struct {
	Node      uint32            `json:"node"`
	NodeLabel string            `json:"node_label"`
	NodeType  string            `json:"node_type"`
	Window    string            `json:"window"`
	Timezone  string            `json:"timezone"`
	Start     int64             `json:"start"`
	End       int64             `json:"end"`
	InBytes   uint64            `json:"in_bytes"`
	OutBytes  uint64            `json:"out_bytes"`
	In        []trafficFlowSide `json:"in"`
	Out       []trafficFlowSide `json:"out"`
}

type flowAggregate struct {
	bytes   uint64
	packets uint64
}

func trafficFlowRange(window string, now time.Time, loc *time.Location) (time.Time, time.Time, bool) {
	switch window {
	case "5m":
		return now.Add(-5 * time.Minute), now, true
	case "1h":
		return now.Add(-time.Hour), now, true
	case "hour":
		t := now.In(loc)
		start := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, loc)
		return start, now, true
	case "day":
		t := now.In(loc)
		start := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
		return start, now, true
	default:
		return time.Time{}, time.Time{}, false
	}
}

// trafficFlow returns the ingress and egress neighbors of one node,
// aggregated from the node-local 5-minute buckets. The left side uses
// rows where the bucket's node is the destination; the right side uses
// rows where the same node is the source. A row is never counted on both
// sides, and other nodes' rows are ignored.
type trafficFlowQuery struct {
	Node     textParam `json:"node"`
	Window   string    `json:"window"`
	Timezone string    `json:"timezone"`
}

func (s *Server) trafficFlow(w http.ResponseWriter, r *http.Request) {
	var q trafficFlowQuery
	if !s.readAPI(w, r, &q) {
		return
	}
	if s.trafficKV == nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "traffic store is not configured")
		return
	}
	node, err := strconv.ParseUint(string(q.Node), 10, 32)
	if err != nil || node == 0 {
		s.apiError(w, r, http.StatusBadRequest, "node must be a positive node id")
		return
	}
	window := q.Window
	if window == "" {
		window = "1h"
	}
	loc, tzName := timezoneFromName(r, q.Timezone)
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	start, end, ok := trafficFlowRange(window, now, loc)
	if !ok {
		s.apiError(w, r, http.StatusBadRequest, "window must be 5m, 1h, hour or day")
		return
	}

	types := s.trafficNodeTypes(r.Context())
	in := make(map[uint32]*flowAggregate)
	out := make(map[uint32]*flowAggregate)
	all, err := s.trafficKV.List(r.Context(), strings.TrimSuffix(s.trafficPrefix, "/")+"/traffic/")
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	for key, raw := range all {
		p, ok := parseTrafficKey(key)
		if !ok || p.Node != uint32(node) {
			continue
		}
		if p.Bucket < start.Unix() || p.Bucket >= end.Unix() {
			continue
		}
		var value struct {
			Packets uint64 `json:"packets"`
			Bytes   uint64 `json:"bytes"`
		}
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			continue
		}
		switch p.Direction {
		case "in":
			if p.To != uint32(node) || p.From == uint32(node) {
				continue
			}
			if in[p.From] == nil {
				in[p.From] = &flowAggregate{}
			}
			in[p.From].bytes += value.Bytes
			in[p.From].packets += value.Packets
		case "out":
			if p.From != uint32(node) || p.To == uint32(node) {
				continue
			}
			if out[p.To] == nil {
				out[p.To] = &flowAggregate{}
			}
			out[p.To].bytes += value.Bytes
			out[p.To].packets += value.Packets
		}
	}

	side := func(agg map[uint32]*flowAggregate) ([]trafficFlowSide, uint64) {
		rows := make([]trafficFlowSide, 0, len(agg))
		var total uint64
		for id, a := range agg {
			rows = append(rows, trafficFlowSide{
				Neighbor: id,
				Label:    trafficLabel(id, types),
				Type:     trafficType(id, types),
				Bytes:    a.bytes,
				Packets:  a.packets,
			})
			total += a.bytes
		}
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].Bytes != rows[j].Bytes {
				return rows[i].Bytes > rows[j].Bytes
			}
			return rows[i].Neighbor < rows[j].Neighbor
		})
		return rows, total
	}
	inRows, inTotal := side(in)
	outRows, outTotal := side(out)
	s.apiData(w, r, trafficFlowResponse{
		Node:      uint32(node),
		NodeLabel: trafficLabel(uint32(node), types),
		NodeType:  trafficType(uint32(node), types),
		Window:    window,
		Timezone:  tzName,
		Start:     start.Unix(),
		End:       end.Unix(),
		InBytes:   inTotal,
		OutBytes:  outTotal,
		In:        inRows,
		Out:       outRows,
	})
}
