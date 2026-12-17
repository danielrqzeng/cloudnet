package embed

import (
	"net"
	"sync"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func TestSACKFastRetransmit(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	path := &sessionPath{
		conn: client,
		addr: "test",
	}
	s := &sessionConn{
		id:           1,
		paths:        []*sessionPath{path},
		primary:      path,
		sendBuf:      make(map[uint32][]byte),
		sentOn:       make(map[uint32]*sessionPath),
		retransmitAt: make(map[uint32]time.Time),
	}
	s.cond = sync.NewCond(&s.mu)
	for seq := uint32(1); seq <= 5; seq++ {
		s.sendBuf[seq] = []byte{byte(seq)}
		s.sentOn[seq] = path
		s.unacked++
	}

	frames := make(chan tunnel.Frame, 4)
	go func() {
		for {
			f, err := tunnel.ReadFrame(server)
			if err != nil {
				return
			}
			frames <- f
		}
	}()

	s.onSack(2, tunnel.EncodeSACK([]tunnel.SACKRange{{
		Start: 5,
		End:   5,
	}}))
	got := map[uint32]bool{}
	for i := 0; i < 2; i++ {
		select {
		case f := <-frames:
			got[f.Seq] = true
		case <-time.After(time.Second):
			t.Fatal("no retransmit")
		}
	}
	if !got[3] || !got[4] || got[5] {
		t.Fatalf("retransmitted %v", got)
	}
}

func TestRTORetransmit(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	path := &sessionPath{
		conn: client,
		addr: "test",
		rto:  10 * time.Millisecond,
	}
	s := &sessionConn{
		id:           1,
		paths:        []*sessionPath{path},
		primary:      path,
		sendBuf:      make(map[uint32][]byte),
		sentOn:       make(map[uint32]*sessionPath),
		retransmitAt: make(map[uint32]time.Time),
		sentAt:       make(map[uint32]time.Time),
		rto:          time.Hour,
	}
	s.cond = sync.NewCond(&s.mu)
	s.sendBuf[1] = []byte("x")
	s.sentOn[1] = path
	s.sentAt[1] = time.Now().Add(-time.Second)
	s.unacked = 1

	frames := make(chan tunnel.Frame, 1)
	go func() {
		f, err := tunnel.ReadFrame(server)
		if err == nil {
			frames <- f
		}
	}()
	s.retransmitOnce()
	select {
	case f := <-frames:
		if f.Seq != 1 {
			t.Fatalf("seq %d", f.Seq)
		}
	case <-time.After(time.Second):
		t.Fatal("no RTO retransmit")
	}
}

func TestCoupledCWND(t *testing.T) {
	path := &sessionPath{
		addr:     "p",
		cwnd:     64 << 10,
		ssthresh: 256 << 10,
		inFlight: 1,
	}
	s := &sessionConn{
		paths:         []*sessionPath{path},
		primary:       path,
		totalCWND:     1000,
		totalSsthresh: 2000,
		totalInFlight: 100,
		sendBuf:       map[uint32][]byte{1: []byte("x")},
		sentOn:        map[uint32]*sessionPath{1: path},
		retransmitAt:  make(map[uint32]time.Time),
	}
	s.releaseLocked(1, []byte("x"), time.Now())
	if s.totalInFlight != 99 {
		t.Fatalf("inflight %d", s.totalInFlight)
	}
	if s.totalCWND <= 1000 {
		t.Fatalf("cwnd %d", s.totalCWND)
	}
	if path.inFlight != 0 {
		t.Fatalf("path inflight %d", path.inFlight)
	}
}
