package sessionwire

import (
	"io"
	"net"
	"testing"
	"time"
)

func TestChunkRoundTrip(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	sent := []int64{}
	now := time.Unix(100, 123456789)
	sender := New(a, func() time.Time { return now }, nil)
	receiver := New(b, nil, func(ts int64, n int) {
		sent = append(sent, ts)
		if ts != now.UnixNano() {
			t.Fatalf("timestamp = %d", ts)
		}
	})
	payload := make([]byte, maxChunk+17)
	for i := range payload {
		payload[i] = byte(i)
	}
	go func() {
		_, _ = sender.Write(payload)
		_ = sender.Close()
	}()
	got, err := io.ReadAll(receiver)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(payload) {
		t.Fatalf("len = %d", len(got))
	}
	for i := range got {
		if got[i] != payload[i] {
			t.Fatalf("byte %d = %d", i, got[i])
		}
	}
	if len(sent) != 2 {
		t.Fatalf("callbacks = %d", len(sent))
	}
}
