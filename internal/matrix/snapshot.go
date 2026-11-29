package matrix

import (
	"sort"

	"github.com/danielrqzeng/cloudnet/internal/topology"
)

type LinkMetric struct {
	From   uint32  `json:"from"`
	To     uint32  `json:"to"`
	RTTms  float64 `json:"rtt_ms"`
	Loss   float64 `json:"loss"`
	Jitter float64 `json:"jitter"`
	Cost   float64 `json:"cost"`
}

type PathMetric struct {
	From  uint32  `json:"from"`
	To    uint32  `json:"to"`
	RTTms float64 `json:"rtt_ms"`
	Loss  float64 `json:"loss"`
}

type Snapshot struct {
	Version int64        `json:"version"`
	Links   []LinkMetric `json:"links"`
	Paths   []PathMetric `json:"paths,omitempty"`
}

func (s *Store) Export() Snapshot {
	snap := s.Snapshot()
	out := Snapshot{Links: make([]LinkMetric, 0, len(snap))}
	for e, m := range snap {
		out.Links = append(out.Links, LinkMetric{
			From: e.From, To: e.To,
			RTTms: m.RTTms, Loss: m.Loss, Jitter: m.Jitter, Cost: m.Cost,
		})
	}
	sort.Slice(out.Links, func(i, j int) bool {
		if out.Links[i].From != out.Links[j].From {
			return out.Links[i].From < out.Links[j].From
		}
		return out.Links[i].To < out.Links[j].To
	})
	return out
}

func (s *Store) Replace(links []LinkMetric) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.edges = make(map[topology.Edge]topology.Metrics, len(links))
	for _, l := range links {
		s.edges[topology.Edge{From: l.From, To: l.To}] = topology.Metrics{
			RTTms: l.RTTms, Loss: l.Loss, Jitter: l.Jitter, Cost: l.Cost,
		}
	}
}

func (s *PathStore) Export() []PathMetric {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PathMetric, 0, len(s.paths))
	for e, m := range s.paths {
		out = append(out, PathMetric{From: e.From, To: e.To, RTTms: m.RTTms, Loss: m.Loss})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].From != out[j].From {
			return out[i].From < out[j].From
		}
		return out[i].To < out[j].To
	})
	return out
}

func (s *PathStore) Replace(paths []PathMetric) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paths = make(map[topology.Edge]PathMetrics, len(paths))
	for _, p := range paths {
		s.paths[topology.Edge{From: p.From, To: p.To}] = PathMetrics{RTTms: p.RTTms, Loss: p.Loss}
	}
}
