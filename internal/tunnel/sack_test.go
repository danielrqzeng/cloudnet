package tunnel

import "testing"

func TestSACKEncoding(t *testing.T) {
	in := []SACKRange{{
		Start: 3,
		End:   5,
	}, {
		Start: 8,
		End:   8,
	}}
	got := DecodeSACK(EncodeSACK(in))
	if len(got) != 2 || got[0] != in[0] || got[1] != in[1] {
		t.Fatalf("got %+v", got)
	}
	if DecodeSACK([]byte{1, 2, 3}) != nil {
		t.Fatal("malformed payload accepted")
	}
}
