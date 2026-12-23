package mgr

import (
	"net/http"
	"strconv"
	"time"
)

type sessionNodeRow struct {
	NodeID    uint32 `json:"node_id"`
	NodeLabel string `json:"node_label"`
	Created   uint64 `json:"created"`
	Handled   uint64 `json:"handled"`
}

// sessionNodes returns completed-session counts grouped by each session's
// entry gateway and target embed. It deliberately reads direction telemetry
// rather than the live sessionstats snapshot: the chart is a cumulative view
// of finished sessions in a date/hour window, not a point-in-time counter.
type sessionNodesQuery struct {
	Day      string    `json:"day"`
	Hour     textParam `json:"hour"`
	Timezone string    `json:"timezone"`
}

func (s *Server) sessionNodes(w http.ResponseWriter, r *http.Request) {
	var q sessionNodesQuery
	if !s.readAPI(w, r, &q) {
		return
	}
	if s.telemetryStore == nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "telemetry store is not configured")
		return
	}
	loc, tzName := timezoneFromName(r, q.Timezone)
	day := q.Day
	if day == "" {
		s.apiError(w, r, http.StatusBadRequest, "day is required")
		return
	}
	startDay, err := time.ParseInLocation("2006-01-02", day, loc)
	if err != nil {
		s.apiError(w, r, http.StatusBadRequest, "day must be YYYY-MM-DD")
		return
	}
	start, end := startDay.Unix(), startDay.AddDate(0, 0, 1).Unix()
	var hour *int
	if raw := string(q.Hour); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 23 {
			s.apiError(w, r, http.StatusBadRequest, "hour must be 0..23")
			return
		}
		hour = &n
		hourStart := time.Date(startDay.Year(), startDay.Month(), startDay.Day(), n, 0, 0, 0, loc)
		start, end = hourStart.Unix(), hourStart.Add(time.Hour).Unix()
	}
	counts, err := s.telemetryStore.AggregateNodes(r.Context(), start, end)
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	names := make(map[uint32]string)
	if nodes, err := s.store.ListNodes(r.Context(), nil); err == nil {
		for _, n := range nodes {
			if n.Index != 0 && n.ID != "" {
				names[n.Index] = n.ID
			}
		}
	}
	rows := make([]sessionNodeRow, 0, len(counts))
	for _, c := range counts {
		label := names[c.NodeID]
		if label == "" {
			label = strconv.FormatUint(uint64(c.NodeID), 10)
		}
		rows = append(rows, sessionNodeRow{
			NodeID:    c.NodeID,
			NodeLabel: label,
			Created:   c.Created,
			Handled:   c.Handled,
		})
	}
	out := map[string]any{
		"timezone": tzName,
		"day":      day,
		"rows":     rows,
	}
	if hour != nil {
		out["hour"] = *hour
	}
	s.apiData(w, r, out)
}
