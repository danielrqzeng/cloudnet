package embed

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

type blockingTestStream struct {
	closed chan struct{}
	once   sync.Once
}

func (s *blockingTestStream) Read([]byte) (int, error) {
	<-s.closed
	return 0, io.EOF
}

func (s *blockingTestStream) Write(p []byte) (int, error) { return len(p), nil }

func (s *blockingTestStream) Close() error {
	s.once.Do(func() { close(s.closed) })
	return nil
}

type blockingTestMux struct {
	stream transport.Stream
}

func (m *blockingTestMux) Open(context.Context) (transport.Stream, error) {
	return m.stream, nil
}

func (m *blockingTestMux) AcceptStream(context.Context) (transport.Stream, error) {
	select {}
}

func (m *blockingTestMux) Close() error { return nil }

func TestControlTimesOutBlockedStream(t *testing.T) {
	n := &Node{cfg: Config{SelfNodeID: 1, GatewayNodeID: 2}}
	mux := &blockingTestMux{stream: &blockingTestStream{closed: make(chan struct{})}}
	n.link = mux

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := n.control(ctx, tunnel.ControlRequest{
		Version:   1,
		Op:        tunnel.ControlRenew,
		RequestID: "test",
	}); err == nil {
		t.Fatal("control returned nil error for a blocked stream")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("control took %s; stream close on context should unblock it", elapsed)
	}
	n.mu.Lock()
	link := n.link
	n.mu.Unlock()
	if link != nil {
		t.Fatal("control should clear the suspect EdgeLink after a timeout")
	}
}
