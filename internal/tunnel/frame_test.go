package tunnel

import (
	"bytes"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	f := Frame{
		Type:    TypeOpen,
		Flags:   1,
		Session: 42,
		Stream:  7,
		Seq:     1,
		SrcNode: 1,
		DstNode: 2,
		TTL:     8,
		HopList: []uint32{2, 3},
		Path:    []uint32{100, 101, 1},
		Payload: []byte("hello"),
	}
	b, err := Encode(f)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if got.Session != 42 || got.Stream != 7 || got.DstNode != 2 || got.SrcNode != 1 {
		t.Fatalf("header mismatch: %+v", got)
	}
	if !bytes.Equal(got.Payload, []byte("hello")) {
		t.Fatalf("payload %q", got.Payload)
	}
	if len(got.HopList) != 2 || got.HopList[0] != 2 || got.HopList[1] != 3 {
		t.Fatalf("hops %v", got.HopList)
	}
	if len(got.Path) != 3 || got.Path[0] != 100 || got.Path[2] != 1 {
		t.Fatalf("path %v", got.Path)
	}
}

func TestFrameEmptyPayload(t *testing.T) {
	b, err := Encode(Frame{
		Type:    TypePing,
		Session: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Payload) != 0 || got.Type != TypePing {
		t.Fatalf("got %+v", got)
	}
}

func TestDecodeRejectsBadInput(t *testing.T) {
	if _, err := Decode(make([]byte, 10)); err != ErrShortFrame {
		t.Fatalf("short: %v", err)
	}
	b, _ := Encode(Frame{Type: TypePing})
	b[0] = 2
	if _, err := Decode(b); err != ErrBadVersion {
		t.Fatalf("version: %v", err)
	}
	b, _ = Encode(Frame{
		Type:    TypePing,
		Payload: []byte("x"),
	})
	b[39] = 99
	if _, err := Decode(b); err != ErrBadPayloadLen {
		t.Fatalf("payload len: %v", err)
	}
}

func FuzzDecode(f *testing.F) {
	b, _ := Encode(Frame{
		Type:    TypeOpen,
		HopList: []uint32{2},
		Payload: []byte("x"),
	})
	f.Add(b)
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = Decode(data)
	})
}
