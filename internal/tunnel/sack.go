package tunnel

import "encoding/binary"

// SACKRange is an inclusive range of received sequence numbers above the
// cumulative ACK.
type SACKRange struct {
	// Start is the first received sequence in the range.
	Start uint32
	// End is the last received sequence in the range.
	End uint32
}

// EncodeSACK encodes up to 128 inclusive sequence ranges.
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

// DecodeSACK decodes inclusive sequence ranges.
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
