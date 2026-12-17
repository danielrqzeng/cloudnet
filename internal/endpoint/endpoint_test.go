package endpoint

import (
	"io"
	"net"
	"testing"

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

func TestDeliverFrame(t *testing.T) {
	backendPort := startEcho(t)

	e := New(Config{})
	server, client := net.Pipe()
	defer client.Close()
	go e.deliverFrame(server, tunnel.Frame{
		Type:    tunnel.TypeOpen,
		Session: 1,
		Payload: tunnel.PortPayload(backendPort),
	})

	if _, err := client.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(client, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("got %q", buf)
	}
}
