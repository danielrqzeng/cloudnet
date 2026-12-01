package tunnel

import (
	"encoding/binary"
	"math"
)

// DatagramStats 由接收端发回给入站代理。
type DatagramStats struct {
	// Received 是收到的数据报总数。
	Received uint64
	// Lost 是估算的序列号空洞数。
	Lost uint64
	// Reordered 是乱序计数。
	Reordered uint64
	// JitterMS 是以毫秒计的实测抖动。
	JitterMS float64
}

// EncodeDatagramStats 把统计信息编码为固定的 32 字节线路格式。
func EncodeDatagramStats(s DatagramStats) []byte {
	b := make([]byte, 32)
	binary.BigEndian.PutUint64(b[0:8], s.Received)
	binary.BigEndian.PutUint64(b[8:16], s.Lost)
	binary.BigEndian.PutUint64(b[16:24], s.Reordered)
	binary.BigEndian.PutUint64(b[24:32], math.Float64bits(s.JitterMS))
	return b
}

// DecodeDatagramStats 解码固定的 32 字节统计载荷。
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
