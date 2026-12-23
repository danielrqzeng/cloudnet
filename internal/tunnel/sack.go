package tunnel

import "encoding/binary"

// SACKRange 是累计 ACK 之上已接收序列号的
// 闭区间。
type SACKRange struct {
	// Start 是区间内第一个已接收的序列号。
	Start uint32
	// End 是区间内最后一个已接收的序列号。
	End uint32
}

// EncodeSACK 编码最多 128 个闭序列区间。
func EncodeSACK(ranges []SACKRange) []byte {
	if len(ranges) > 128 {
		ranges = ranges[:128]
	}
	buf := make([]byte, 8*len(ranges))
	for i, r := range ranges {
		binary.BigEndian.PutUint32(buf[i*8:], r.Start)
		binary.BigEndian.PutUint32(buf[i*8+4:], r.End)
	}
	return buf
}

// DecodeSACK 解码闭序列区间。
func DecodeSACK(b []byte) []SACKRange {
	if len(b)%8 != 0 {
		return nil
	}
	out := make([]SACKRange, 0, len(b)/8)
	for i := 0; i+8 <= len(b); i += 8 {
		start := binary.BigEndian.Uint32(b[i:])
		end := binary.BigEndian.Uint32(b[i+4:])
		if end < start {
			continue
		}
		out = append(out, SACKRange{
			Start: start,
			End:   end,
		})
	}
	return out
}
