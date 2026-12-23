package sessiontelemetry

import "sort"

// LatencyBounds are upper bounds (milliseconds) for the compact latency
// histograms stored per session. Percentiles are reported as the upper bound
// of the bucket that contains the requested rank.
var LatencyBounds = []float64{0.1, 0.25, 0.5, 1, 2, 5, 10, 20, 50, 100, 200, 500, 1000, 2000, 5000}

// Histogram stores packet counts in fixed latency buckets. It is deliberately
// small so a session can be persisted and exchanged without growing with the
// number of packets.
type Histogram struct {
	Counts []uint64 `json:"counts"`
}

func NewHistogram() Histogram {
	return Histogram{Counts: make([]uint64, len(LatencyBounds))}
}

func (h *Histogram) ensure() {
	if len(h.Counts) != len(LatencyBounds) {
		h.Counts = make([]uint64, len(LatencyBounds))
	}
}

// Add records one latency sample in milliseconds.
func (h *Histogram) Add(ms float64) {
	h.ensure()
	if ms < 0 {
		ms = 0
	}
	i := sort.Search(len(LatencyBounds), func(i int) bool { return LatencyBounds[i] >= ms })
	if i == len(LatencyBounds) {
		i = len(LatencyBounds) - 1
	}
	h.Counts[i]++
}

// Merge adds another histogram's counts into this one.
func (h *Histogram) Merge(other Histogram) {
	h.ensure()
	other.ensure()
	for i := range h.Counts {
		h.Counts[i] += other.Counts[i]
	}
}

// Total returns the number of recorded samples.
func (h Histogram) Total() uint64 {
	var n uint64
	for _, c := range h.Counts {
		n += c
	}
	return n
}

// Percentile returns the bucket upper bound for the requested percentile
// (0..1). It returns 0 when no samples were recorded.
func (h Histogram) Percentile(p float64) float64 {
	if p < 0 {
		p = 0
	}
	if p > 1 {
		p = 1
	}
	total := h.Total()
	if total == 0 {
		return 0
	}
	rank := uint64(p*float64(total) + 0.999999)
	if rank == 0 {
		rank = 1
	}
	var seen uint64
	for i, c := range h.Counts {
		seen += c
		if seen >= rank {
			if i >= len(LatencyBounds) {
				return LatencyBounds[len(LatencyBounds)-1]
			}
			return LatencyBounds[i]
		}
	}
	return LatencyBounds[len(LatencyBounds)-1]
}

// Percentiles returns the four TP values used by the API.
func (h Histogram) Percentiles() (p50, p75, p90, p99 float64) {
	return h.Percentile(0.50), h.Percentile(0.75), h.Percentile(0.90), h.Percentile(0.99)
}
