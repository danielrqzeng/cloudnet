package tunnel

import (
	"encoding/binary"
	"math"
)

// DatagramStats is sent by the receiving endpoint back to the ingress proxy.
type DatagramStats struct {
	Received  uint64
	Lost      uint64
	Reordered uint64
	JitterMS  float64
}

func EncodeDatagramStats(s DatagramStats) []byte {
	b := make([]byte, 32)
	binary.BigEndian.PutUint64(b[0:8], s.Received)
	binary.BigEndian.PutUint64(b[8:16], s.Lost)
	binary.BigEndian.PutUint64(b[16:24], s.Reordered)
	binary.BigEndian.PutUint64(b[24:32], math.Float64bits(s.JitterMS))
	return b
}

func DecodeDatagramStats(b []byte) (DatagramStats, bool) {
	if len(b) < 32 {
		return DatagramStats{}, false
	}
	return DatagramStats{
		Received:  binary.BigEndian.Uint64(b[0:8]),
		Lost:      binary.BigEndian.Uint64(b[8:16]),
		Reordered: binary.BigEndian.Uint64(b[16:24]),
		JitterMS:  math.Float64frombits(binary.BigEndian.Uint64(b[24:32])),
	}, true
}
