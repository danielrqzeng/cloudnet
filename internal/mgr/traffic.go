package mgr

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
)

// SetTraffic mounts the 5-minute traffic buckets.
func (s *Server) SetTraffic(kv configstore.KV, prefix string) {
	s.trafficKV = kv
	s.trafficPrefix = prefix
}

type trafficPoint struct {
	Bucket    int64  `json:"bucket"`
	Start     string `json:"start"`
	Direction string `json:"direction"`
	Node      uint32 `json:"node"`
	From      uint32 `json:"from"`
	To        uint32 `json:"to"`
	NodeLabel string `json:"node_label"`
	FromLabel string `json:"from_label"`
	ToLabel   string `json:"to_label"`
	Packets   uint64 `json:"packets"`
	Bytes     uint64 `json:"bytes"`
}

type trafficHour struct {
	Hour     int    `json:"hour"`
	InBytes  uint64 `json:"in_bytes"`
	OutBytes uint64 `json:"out_bytes"`
}

type trafficResponse struct {
	Day      string         `json:"day"`
	Timezone string         `json:"timezone"`
	Hour     *int           `json:"hour,omitempty"`
	Buckets  []trafficPoint `json:"buckets"`
	Hours    []trafficHour  `json:"hours"`
	InBytes  uint64         `json:"in_bytes"`
	OutBytes uint64         `json:"out_bytes"`
}

// trafficNodeTypes 返回节点 ID 到类型的映射。embed 等不写 registry 的节点
// 由 ID 段推断，和拓扑页使用同一套规则。
func (s *Server) trafficNodeTypes(ctx context.Context) map[uint32]string {
	types := make(map[uint32]string)
	if s == nil || s.store == nil {
		return types
	}
	if nodes, err := s.store.ListNodes(ctx, nil); err == nil {
		for _, n := range nodes {
			types[n.Index] = n.Type
		}
	}
	return types
}

func trafficType(id uint32, types map[uint32]string) string {
	typ := types[id]
	if typ == "" {
		typ = topologyNodeType(id)
	}
	if typ == "" || typ == "unknown" {
		return ""
	}
	return typ
}

func trafficLabel(id uint32, types map[uint32]string) string {
	typ := trafficType(id, types)
	if typ == "" {
		return strconv.FormatUint(uint64(id), 10)
	}
	return typ + strconv.FormatUint(uint64(id), 10)
}

type trafficQuery struct {
	Day      string    `json:"day"`
	Hour     textParam `json:"hour"`
	Timezone string    `json:"timezone"`
}

func (s *Server) traffic(w http.ResponseWriter, r *http.Request) {
	var in trafficQuery
	if !s.readAPI(w, r, &in) {
		return
	}
	if s.trafficKV == nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "traffic store is not configured")
		return
	}
	loc, tzName := timezoneFromName(r, in.Timezone)
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	day := in.Day
	if day == "" {
		day = now.In(loc).Format("2006-01-02")
	}
	if _, err := time.ParseInLocation("2006-01-02", day, loc); err != nil {
		s.apiError(w, r, http.StatusBadRequest, "day must be YYYY-MM-DD")
		return
	}
	var hour *int
	if raw := string(in.Hour); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 23 {
			s.apiError(w, r, http.StatusBadRequest, "hour must be 0..23")
			return
		}
		hour = &n
	}
	// 流量桶存的是数字 ID；页面按“类型 + ID”展示，便于和拓扑/节点表对照。
	types := s.trafficNodeTypes(r.Context())
	out := trafficResponse{Day: day, Timezone: tzName, Hour: hour, Hours: make([]trafficHour, 24)}
	for i := range out.Hours {
		out.Hours[i].Hour = i
	}
	all, err := s.trafficKV.List(r.Context(), strings.TrimSuffix(s.trafficPrefix, "/")+"/traffic/")
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	for key, raw := range all {
		p, ok := parseTrafficKey(key)
		if !ok {
			continue
		}
		start := time.Unix(p.Bucket, 0).In(loc)
		if start.Format("2006-01-02") != day {
			continue
		}
		var value struct {
			Packets uint64 `json:"packets"`
			Bytes   uint64 `json:"bytes"`
		}
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			continue
		}
		p.Start = start.Format("2006-01-02T15:04:05")
		p.Packets, p.Bytes = value.Packets, value.Bytes
		p.NodeLabel = trafficLabel(p.Node, types)
		p.FromLabel = trafficLabel(p.From, types)
		p.ToLabel = trafficLabel(p.To, types)
		h := start.Hour()
		if p.Direction == "in" {
			out.InBytes += p.Bytes
			out.Hours[h].InBytes += p.Bytes
		} else {
			out.OutBytes += p.Bytes
			out.Hours[h].OutBytes += p.Bytes
		}
		if hour == nil || h == *hour {
			out.Buckets = append(out.Buckets, p)
		}
	}
	sort.Slice(out.Buckets, func(i, j int) bool {
		if out.Buckets[i].Bucket != out.Buckets[j].Bucket {
			return out.Buckets[i].Bucket < out.Buckets[j].Bucket
		}
		if out.Buckets[i].Direction != out.Buckets[j].Direction {
			return out.Buckets[i].Direction < out.Buckets[j].Direction
		}
		if out.Buckets[i].Node != out.Buckets[j].Node {
			return out.Buckets[i].Node < out.Buckets[j].Node
		}
		if out.Buckets[i].From != out.Buckets[j].From {
			return out.Buckets[i].From < out.Buckets[j].From
		}
		return out.Buckets[i].To < out.Buckets[j].To
	})
	s.apiData(w, r, out)
}

func parseTrafficKey(key string) (trafficPoint, bool) {
	parts := strings.Split(strings.Trim(key, "/"), "/")
	at := -1
	for i, p := range parts {
		if p == "traffic" {
			at = i
		}
	}
	if at < 0 || len(parts) != at+6 {
		return trafficPoint{}, false
	}
	// .../traffic/{node}/{bucket}/{dir}/{from}/{to}
	node, err1 := strconv.ParseUint(parts[at+1], 10, 32)
	bucket, err2 := strconv.ParseInt(parts[at+2], 10, 64)
	dir := parts[at+3]
	from, err3 := strconv.ParseUint(parts[at+4], 10, 32)
	to, err4 := strconv.ParseUint(parts[at+5], 10, 32)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || (dir != "in" && dir != "out") {
		return trafficPoint{}, false
	}
	return trafficPoint{Bucket: bucket, Node: uint32(node), Direction: dir, From: uint32(from), To: uint32(to)}, true
}
