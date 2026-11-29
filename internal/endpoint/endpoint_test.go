package endpoint

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func startEcho(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return uint16(ln.Addr().(*net.TCPAddr).Port)
}

func TestUDSDelivery(t *testing.T) {
	backendPort := startEcho(t)
	sock := filepath.Join(t.TempDir(), "ep.sock")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e := New(Config{Socket: sock})
	go func() { _ = e.Run(ctx) }()

	var conn net.Conn
	var err error
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		conn, err = net.Dial("unix", sock)
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if err := tunnel.WriteFrame(conn, tunnel.Frame{
		Type: tunnel.TypeOpen, Session: 1,
		Payload: tunnel.PortPayload(backendPort),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("got %q", buf)
	}
}

func TestTCPIngressSendsOpen(t *testing.T) {
	// Fake proxy ingress.
	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxyLn.Close()
	got := make(chan tunnel.Frame, 1)
	go func() {
		c, err := proxyLn.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		f, err := tunnel.ReadFrame(c)
		if err == nil {
			got <- f
			_, _ = c.Write([]byte("ok"))
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e := New(Config{
		ListenAddr:  "127.0.0.1:0",
		ForwardNode: 2, ForwardPort: 9000,
		ProxyIngress: proxyLn.Addr().String(),
	})
	go func() { _ = e.Run(ctx) }()

	var client net.Conn
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if e.Addr() != "" {
			client, err = net.Dial("tcp", e.Addr())
			if err == nil {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	select {
	case f := <-got:
		if f.Type != tunnel.TypeOpen || f.DstNode != 2 {
			t.Fatalf("frame %+v", f)
		}
		p, _ := tunnel.ParsePort(f.Payload)
		if p != 9000 {
			t.Fatalf("port %d", p)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no OPEN frame")
	}
}
