package mgr

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
)

// SetStat mounts gateway session statistics written by sessionstats.Collector.
func (s *Server) SetStat(kv configstore.KV, prefix string) {
	s.statKV = kv
	s.statPrefix = prefix
}

type statRow struct {
	Bucket          int64  `json:"bucket"`
	Time            string `json:"time"`
	NodeID          uint32 `json:"node_id"`
	NodeLabel       string `json:"node_label"`
	SessionCreated  uint64 `json:"session_created"`
	SessionClosed   uint64 `json:"session_closed"`
	SelfPackets     uint64 `json:"self_packets"`
	SelfBytes       uint64 `json:"self_bytes"`
	ExternalPackets uint64 `json:"external_packets"`
	ExternalBytes   uint64 `json:"external_bytes"`
}

type statResponse struct {
	Day      string    `json:"day,omitempty"`
	Timezone string    `json:"timezone"`
	Hour     *int      `json:"hour,omitempty"`
	Rows     []statRow `json:"rows"`
}

type statAccumulator struct {
	row          statRow
	seenSession  bool
	seenSelf     bool
	seenExternal bool
}

type statQuery struct {
	Day      string    `json:"day"`
	Hour     textParam `json:"hour"`
	From     textParam `json:"from"`
	To       textParam `json:"to"`
	Node     textParam `json:"node"`
	Type     string    `json:"type"`
	Timezone string    `json:"timezone"`
}

func (s *Server) stat(w http.ResponseWriter, r *http.Request) {
	var q statQuery
	if !s.readAPI(w, r, &q) {
		return
	}
	if s.statKV == nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "stat store is not configured")
		return
	}
	loc, tzName := timezoneFromName(r, q.Timezone)
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	day := q.Day
	if day != "" {
		if _, err := time.ParseInLocation("2006-01-02", day, loc); err != nil {
			s.apiError(w, r, http.StatusBadRequest, "day must be YYYY-MM-DD")
			return
		}
	}
	var hour *int
	if raw := string(q.Hour); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 23 {
			s.apiError(w, r, http.StatusBadRequest, "hour must be 0..23")
			return
		}
		hour = &n
		if day == "" {
			day = now.In(loc).Format("2006-01-02")
		}
	}
	var from, to int64
	var hasFrom, hasTo bool
	if raw := string(q.From); raw != "" {
		n, err := parseStatTime(raw)
		if err != nil {
			s.apiError(w, r, http.StatusBadRequest, "from must be a unix timestamp or RFC3339 time")
			return
		}
		from, hasFrom = n, true
	}
	if raw := string(q.To); raw != "" {
		n, err := parseStatTime(raw)
		if err != nil {
			s.apiError(w, r, http.StatusBadRequest, "to must be a unix timestamp or RFC3339 time")
			return
		}
		to, hasTo = n, true
	}
	var node uint32
	var hasNode bool
	if raw := string(q.Node); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			s.apiError(w, r, http.StatusBadRequest, "node must be a numeric node ID")
			return
		}
		node, hasNode = uint32(n), true
	}
	kind := q.Type
	if kind != "" && kind != "session" && kind != "self" && kind != "external" {
		s.apiError(w, r, http.StatusBadRequest, "type must be session, self, or external")
		return
	}

	all, err := s.statKV.List(r.Context(), strings.TrimSuffix(s.statPrefix, "/")+"/stat/")
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	nodeTypes := s.trafficNodeTypes(r.Context())
	accs := make(map[struct {
		bucket int64
		node   uint32
	}]*statAccumulator)
	for key, raw := range all {
		bucket, nodeID, typ, ok := parseStatKey(key)
		if !ok {
			continue
		}
		if hasNode && nodeID != node {
			continue
		}
		start := time.Unix(bucket, 0).In(loc)
		if day != "" && start.Format("2006-01-02") != day {
			continue
		}
		if hour != nil && start.Hour() != *hour {
			continue
		}
		if hasFrom && bucket < from {
			continue
		}
		if hasTo && bucket > to {
			continue
		}
		k := struct {
			bucket int64
			node   uint32
		}{bucket, nodeID}
		acc := accs[k]
		if acc == nil {
			acc = &statAccumulator{row: statRow{Bucket: bucket, NodeID: nodeID}}
			accs[k] = acc
		}
		switch typ {
		case "session":
			var v struct {
				Created uint64 `json:"created"`
				Closed  uint64 `json:"closed"`
			}
			if json.Unmarshal([]byte(raw), &v) != nil {
				continue
			}
			acc.row.SessionCreated += v.Created
			acc.row.SessionClosed += v.Closed
			acc.seenSession = acc.seenSession || v.Created > 0 || v.Closed > 0
		case "self", "external":
			var v struct {
				Packets uint64 `json:"packets"`
				Bytes   uint64 `json:"bytes"`
			}
			if json.Unmarshal([]byte(raw), &v) != nil {
				continue
			}
			if typ == "self" {
				acc.row.SelfPackets += v.Packets
				acc.row.SelfBytes += v.Bytes
				acc.seenSelf = acc.seenSelf || v.Packets > 0 || v.Bytes > 0
			} else {
				acc.row.ExternalPackets += v.Packets
				acc.row.ExternalBytes += v.Bytes
				acc.seenExternal = acc.seenExternal || v.Packets > 0 || v.Bytes > 0
			}
		}
	}
	out := statResponse{Day: day, Timezone: tzName, Hour: hour, Rows: make([]statRow, 0, len(accs))}
	for _, acc := range accs {
		if kind != "" {
			selected := (kind == "session" && acc.seenSession) ||
				(kind == "self" && acc.seenSelf) ||
				(kind == "external" && acc.seenExternal)
			if !selected {
				continue
			}
			if kind != "session" {
				acc.row.SessionCreated, acc.row.SessionClosed = 0, 0
			}
			if kind != "self" {
				acc.row.SelfPackets, acc.row.SelfBytes = 0, 0
			}
			if kind != "external" {
				acc.row.ExternalPackets, acc.row.ExternalBytes = 0, 0
			}
		} else if !(acc.seenSession || acc.seenSelf || acc.seenExternal) {
			continue
		}
		acc.row.Time = time.Unix(acc.row.Bucket, 0).In(loc).Format(time.RFC3339)
		acc.row.NodeLabel = statNodeLabel(acc.row.NodeID, nodeTypes)
		out.Rows = append(out.Rows, acc.row)
	}
	sort.Slice(out.Rows, func(i, j int) bool {
		if out.Rows[i].Bucket != out.Rows[j].Bucket {
			return out.Rows[i].Bucket < out.Rows[j].Bucket
		}
		return out.Rows[i].NodeID < out.Rows[j].NodeID
	})
	s.apiData(w, r, out)
}

func parseStatKey(key string) (int64, uint32, string, bool) {
	parts := strings.Split(strings.Trim(key, "/"), "/")
	at := -1
	for i, p := range parts {
		if p == "stat" {
			at = i
		}
	}
	// .../stat/{bucket}/{nodeID}/{type}
	if at < 0 || len(parts) != at+4 {
		return 0, 0, "", false
	}
	bucket, err := strconv.ParseInt(parts[at+1], 10, 64)
	if err != nil {
		return 0, 0, "", false
	}
	node, err := strconv.ParseUint(parts[at+2], 10, 32)
	if err != nil {
		return 0, 0, "", false
	}
	typ := parts[at+3]
	if typ != "session" && typ != "self" && typ != "external" {
		return 0, 0, "", false
	}
	return bucket, uint32(node), typ, true
}

func parseStatTime(raw string) (int64, error) {
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return n, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return 0, err
	}
	return t.Unix(), nil
}

func statNodeLabel(id uint32, types map[uint32]string) string {
	typ := trafficType(id, types)
	if typ == "" {
		return strconv.FormatUint(uint64(id), 10)
	}
	return typ + "-" + strconv.FormatUint(uint64(id), 10)
}
