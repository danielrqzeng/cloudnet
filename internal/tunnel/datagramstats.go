package tunnel

import (
	"encoding/binary"
	"math"
)

// DatagramStats is sent by the receiving endpoint back to the ingress proxy.
type DatagramStats struct {
	// Received is the total datagrams received.
	Received uint64
	// Lost is the estimated sequence gap count.
	Lost uint64
	// Reordered is the out-of-order count.
	Reordered uint64
	// JitterMS is the measured jitter in milliseconds.
	JitterMS float64
}

// EncodeDatagramStats encodes stats into the fixed 32-byte wire form.
func EncodeDatagramStats(s DatagramStats) []byte {
	b := make([]byte, 32)
	binary.BigEndian.PutUint64(b[0:8], s.Received)
	binary.BigEndian.PutUint64(b[8:16], s.Lost)
	binary.BigEndian.PutUint64(b[16:24], s.Reordered)
	binary.BigEndian.PutUint64(b[24:32], math.Float64bits(s.JitterMS))
	return b
}

// DecodeDatagramStats decodes a fixed 32-byte stats payload.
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
