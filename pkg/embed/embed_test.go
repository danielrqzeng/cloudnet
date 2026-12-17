package embed

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func TestDialSendsOpen(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	got := make(chan tunnel.Frame, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		f, err := tunnel.ReadFrame(c)
		if err != nil {
			return
		}
		got <- f
		_, _ = c.Write([]byte("pong"))
	}()

	n, err := New(Config{
		NodeID:       1,
		ProxyIngress: ln.Addr().String(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := n.Dial(ctx, 2, 9000)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	select {
	case f := <-got:
		if f.DstNode != 2 || f.Type != tunnel.TypeOpen {
			t.Fatalf("frame %+v", f)
		}
		p, _ := tunnel.ParsePort(f.Payload)
		if p != 9000 {
			t.Fatalf("port %d", p)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no OPEN")
	}

	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "pong" {
		t.Fatalf("got %q", buf)
	}
}
