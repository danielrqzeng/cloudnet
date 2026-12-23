package session

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// HTTPSink 异步地将会话数据分批发送到 mgr。
type HTTPSink struct {
	url    string
	client *http.Client
	ch     chan Batch
	cancel context.CancelFunc
	done   chan struct{}
}

// NewHTTPSink 创建一个批量 HTTP 遥测接收端。
func NewHTTPSink(url string, client *http.Client) *HTTPSink {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &HTTPSink{
		url:    url,
		client: client,
		ch:     make(chan Batch, 256),
		cancel: cancel,
		done:   make(chan struct{}),
	}
	go s.run(ctx)
	return s
}

// Write 提交一个遥测批次。
func (s *HTTPSink) Write(batch Batch) {
	select {
	case s.ch <- batch:
	default:
		// 指标有意设计为可丢失；丢弃而不是阻塞数据路径。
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

// Close 刷新并停止接收端。
func (s *HTTPSink) Close() {
	s.cancel()
	<-s.done
}

// MemorySink 用于测试。
type MemorySink struct {
	Batches chan Batch
}

// NewMemorySink 创建一个用于测试的内存遥测接收端。
func NewMemorySink() *MemorySink {
	return &MemorySink{Batches: make(chan Batch, 128)}
}

// Write 将批次存储在内存中。
func (s *MemorySink) Write(batch Batch) {
	select {
	case s.Batches <- batch:
	default:
	}
}
