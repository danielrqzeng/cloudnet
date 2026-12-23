package transport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// newMuxPair 用 net.Pipe 建立一对已握手完成的 initiator/acceptor 会话。
func newMuxPair(t *testing.T) (*MuxSession, *MuxSession) {
	t.Helper()

	cInit, cAcc := net.Pipe()
	type result struct {
		sess *MuxSession
		err  error
	}
	accCh := make(chan result, 1)
	go func() {
		sess, err := NewMuxSession(cAcc, false)
		accCh <- result{sess: sess, err: err}
	}()

	init, err := NewMuxSession(cInit, true)
	if err != nil {
		_ = cInit.Close()
		_ = cAcc.Close()
		t.Fatalf("new initiator session: %v", err)
	}
	res := <-accCh
	if res.err != nil {
		_ = init.Close()
		_ = cAcc.Close()
		t.Fatalf("new acceptor session: %v", res.err)
	}

	t.Cleanup(func() {
		_ = init.Close()
		_ = res.sess.Close()
	})
	return init, res.sess
}

// echoOnce 在 s 上循环回写读到的数据，直到读端返回 EOF。
func echoOnce(s Stream) <-chan error {
	errCh := make(chan error, 1)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := s.Read(buf)
			if n > 0 {
				if _, werr := s.Write(buf[:n]); werr != nil {
					errCh <- werr
					return
				}
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					errCh <- nil
				} else {
					errCh <- err
				}
				return
			}
		}
	}()
	return errCh
}

func testContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(context.Background(), 5*time.Second)
}

// TestMuxEchoBidirectional 验证两个方向都能 Open/Accept 并原样回显。
func TestMuxEchoBidirectional(t *testing.T) {
	init, acc := newMuxPair(t)
	ctx, cancel := testContext(t)
	defer cancel()

	// initiator 打开，acceptor 接受。
	client, err := init.Open(ctx)
	if err != nil {
		t.Fatalf("initiator open: %v", err)
	}
	server, err := acc.AcceptStream(ctx)
	if err != nil {
		t.Fatalf("acceptor accept: %v", err)
	}
	if id := client.(*MuxStream).ID(); id%2 == 0 {
		t.Errorf("initiator stream id %d is not odd", id)
	}
	if client.(*MuxStream).ID() != server.(*MuxStream).ID() {
		t.Errorf("accepted stream id %d, want %d", server.(*MuxStream).ID(), client.(*MuxStream).ID())
	}

	echoErr := echoOnce(server)
	if _, err := client.Write([]byte("ping")); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(client, buf); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if string(buf) != "ping" {
		t.Fatalf("echo = %q, want %q", buf, "ping")
	}
	if err := client.Close(); err != nil {
		t.Fatalf("close client stream: %v", err)
	}
	if err := <-echoErr; err != nil {
		t.Fatalf("echo goroutine: %v", err)
	}

	// acceptor 反向打开，initiator 接受。
	serverReverse, err := acc.Open(ctx)
	if err != nil {
		t.Fatalf("acceptor open: %v", err)
	}
	clientReverse, err := init.AcceptStream(ctx)
	if err != nil {
		t.Fatalf("initiator accept: %v", err)
	}
	if id := serverReverse.(*MuxStream).ID(); id%2 != 0 {
		t.Errorf("acceptor stream id %d is not even", id)
	}

	echoErr = echoOnce(clientReverse)
	if _, err := serverReverse.Write([]byte("pong")); err != nil {
		t.Fatalf("reverse write: %v", err)
	}
	if _, err := io.ReadFull(serverReverse, buf); err != nil {
		t.Fatalf("reverse read: %v", err)
	}
	if string(buf) != "pong" {
		t.Fatalf("reverse echo = %q, want %q", buf, "pong")
	}
	if err := serverReverse.Close(); err != nil {
		t.Fatalf("close reverse stream: %v", err)
	}
	if err := <-echoErr; err != nil {
		t.Fatalf("reverse echo goroutine: %v", err)
	}
}

// TestMuxConcurrentStreams 并发传输两条较大的流，验证数据不串且不丢。
func TestMuxConcurrentStreams(t *testing.T) {
	init, acc := newMuxPair(t)
	ctx, cancel := testContext(t)
	defer cancel()

	const (
		streamCount = 2
		size        = 160 * 1024 // 跨多个 64KB 帧
	)
	payloads := make([][]byte, streamCount)
	for i := range payloads {
		b := make([]byte, size)
		for j := range b {
			b[j] = byte('A' + i)
		}
		b[0] = byte(i)
		b[1] = byte(i >> 8)
		payloads[i] = b
	}

	clients := make([]Stream, streamCount)
	servers := make([]Stream, streamCount)
	for i := 0; i < streamCount; i++ {
		c, err := init.Open(ctx)
		if err != nil {
			t.Fatalf("open stream %d: %v", i, err)
		}
		srv, err := acc.AcceptStream(ctx)
		if err != nil {
			t.Fatalf("accept stream %d: %v", i, err)
		}
		if c.(*MuxStream).ID() != srv.(*MuxStream).ID() {
			t.Fatalf("stream %d id mismatch: %d != %d", i, c.(*MuxStream).ID(), srv.(*MuxStream).ID())
		}
		clients[i] = c
		servers[i] = srv
	}
	if clients[0].(*MuxStream).ID() == clients[1].(*MuxStream).ID() {
		t.Fatalf("duplicate stream id %d", clients[0].(*MuxStream).ID())
	}

	var wg sync.WaitGroup
	errCh := make(chan error, streamCount*2)
	for i := 0; i < streamCount; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := clients[i].Write(payloads[i]); err != nil {
				errCh <- fmt.Errorf("stream %d write: %w", i, err)
				return
			}
			if err := clients[i].Close(); err != nil {
				errCh <- fmt.Errorf("stream %d close: %w", i, err)
			}
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := io.ReadAll(servers[i])
			if err != nil {
				errCh <- fmt.Errorf("stream %d read: %w", i, err)
				return
			}
			if !bytes.Equal(got, payloads[i]) {
				errCh <- fmt.Errorf("stream %d got %d bytes, want %d (data crossed?)", i, len(got), len(payloads[i]))
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
}

// TestMuxLargeWrite 验证单次超过 64KB 的 Write 会被正确拆帧并还原。
func TestMuxLargeWrite(t *testing.T) {
	init, acc := newMuxPair(t)
	ctx, cancel := testContext(t)
	defer cancel()

	client, err := init.Open(ctx)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	server, err := acc.AcceptStream(ctx)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}

	payload := make([]byte, muxMaxPayload+4096)
	for i := range payload {
		payload[i] = byte(i*31 + 7)
	}
	go func() {
		_, _ = client.Write(payload)
		_ = client.Close()
	}()

	got, err := io.ReadAll(server)
	if err != nil {
		t.Fatalf("read all: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("got %d bytes, want %d", len(got), len(payload))
	}
}

// TestMuxStreamCloseEOF 验证 Close 发 FIN、对端 Read 得到 EOF，
// 且本端关闭后读写分别返回 EOF 和错误。
func TestMuxStreamCloseEOF(t *testing.T) {
	init, acc := newMuxPair(t)
	ctx, cancel := testContext(t)
	defer cancel()

	client, err := init.Open(ctx)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	server, err := acc.AcceptStream(ctx)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}

	if _, err := client.Write([]byte("bye")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	got, err := io.ReadAll(server)
	if err != nil {
		t.Fatalf("read after FIN: %v", err)
	}
	if string(got) != "bye" {
		t.Fatalf("got %q, want %q", got, "bye")
	}
	if n, err := server.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("read after FIN = %d, %v; want 0, io.EOF", n, err)
	}

	// 本端关闭后 Read 返回 EOF，Write 返回错误。
	if err := server.Close(); err != nil {
		t.Fatalf("close server stream: %v", err)
	}
	if _, err := server.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("read after local close = %v, want io.EOF", err)
	}
	if _, err := server.Write([]byte("x")); !errors.Is(err, ErrMuxStreamClosed) {
		t.Fatalf("write after local close = %v, want ErrMuxStreamClosed", err)
	}
}

// TestMuxSessionClose 验证会话关闭会唤醒阻塞的流和后续 Open/Accept。
func TestMuxSessionClose(t *testing.T) {
	init, acc := newMuxPair(t)
	ctx, cancel := testContext(t)
	defer cancel()

	client, err := init.Open(ctx)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	server, err := acc.AcceptStream(ctx)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}

	if err := acc.Close(); err != nil {
		t.Fatalf("close acceptor session: %v", err)
	}

	// acceptor 本地会话关闭后，其上的流立即失败。
	if _, err := server.Read(make([]byte, 1)); err == nil {
		t.Fatal("read on closed session returned nil error")
	}
	if _, err := server.Write([]byte("x")); err == nil {
		t.Fatal("write on closed session returned nil error")
	}

	// initiator 的读循环应发现连接断开并失败所有流。
	readErr := make(chan error, 1)
	go func() {
		_, err := client.Read(make([]byte, 1))
		readErr <- err
	}()
	select {
	case err := <-readErr:
		if err == nil {
			t.Fatal("read on initiator stream returned nil error after peer close")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("read on initiator stream did not unblock after session close")
	}

	if _, err := init.Open(ctx); err == nil {
		t.Fatal("Open on closed session returned nil error")
	}
}

// TestMuxAcceptContext 验证 AcceptStream 会响应 ctx 取消。
func TestMuxAcceptContext(t *testing.T) {
	_, acc := newMuxPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	if _, err := acc.AcceptStream(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("AcceptStream err = %v, want context.DeadlineExceeded", err)
	}
}

// TestMuxBadMagic 验证 acceptor 拒绝错误的魔数。
func TestMuxBadMagic(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	go func() {
		_, _ = a.Write([]byte("XXXXXXX"))
	}()
	if _, err := NewMuxSession(b, false); err == nil {
		t.Fatal("NewMuxSession accepted bad magic")
	}
}
