package tunnel

import "encoding/binary"

// SACKRange is an inclusive range of received sequence numbers above the
// cumulative ACK.
type SACKRange struct {
	Start uint32
	End   uint32
}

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
		out = append(out, SACKRange{Start: start, End: end})
	}
	return out
}
