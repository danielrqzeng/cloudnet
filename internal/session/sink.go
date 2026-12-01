package session

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// HTTPSink batches session data to mgr asynchronously.
type HTTPSink struct {
	url    string
	client *http.Client
	ch     chan Batch
	cancel context.CancelFunc
	done   chan struct{}
}

// NewHTTPSink creates a batched HTTP telemetry sink.
func NewHTTPSink(url string, client *http.Client) *HTTPSink {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &HTTPSink{url: url, client: client, ch: make(chan Batch, 256), cancel: cancel, done: make(chan struct{})}
	go s.run(ctx)
	return s
}

// Write posts one telemetry batch.
func (s *HTTPSink) Write(batch Batch) {
	select {
	case s.ch <- batch:
	default:
		// Metrics are lossy by design; drop instead of blocking the data path.
	}
}

func (s *HTTPSink) run(ctx context.Context) {
	defer close(s.done)
	for {
		select {
		case <-ctx.Done():
			return
		case batch := <-s.ch:
			s.post(ctx, batch)
		}
	}
}

func (s *HTTPSink) post(ctx context.Context, batch Batch) {
	b, err := json.Marshal(batch)
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(b))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

// Close flushes and stops the sink.
func (s *HTTPSink) Close() {
	s.cancel()
	<-s.done
}

// MemorySink is for tests.
type MemorySink struct {
	Batches chan Batch
}

// NewMemorySink creates an in-memory telemetry sink for tests.
func NewMemorySink() *MemorySink {
	return &MemorySink{Batches: make(chan Batch, 128)}
}

// Write stores a batch in memory.
func (s *MemorySink) Write(batch Batch) {
	select {
	case s.Batches <- batch:
	default:
	}
}
