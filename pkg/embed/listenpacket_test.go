package embed

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/endpoint"
)

func TestListenPacketLease(t *testing.T) {
	dir := t.TempDir()
	ctl := filepath.Join(dir, "ctl.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ep := endpoint.New(endpoint.Config{ControlSocket: ctl})
	go func() { _ = ep.Run(ctx) }()
	waitFile(t, ctl)

	n, err := New(Config{ControlSocket: ctl})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	pc, err := n.ListenPacket(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()

	client, err := net.DialUDP("udp", nil, pc.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	_ = pc.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 32)
	nn, addr, err := pc.ReadFrom(buf)
	if err != nil {
		t.Fatal(err)
	}
	if string(buf[:nn]) != "hello" {
		t.Fatalf("got %q", buf[:nn])
	}
	if _, err := pc.WriteTo([]byte("world"), addr); err != nil {
		t.Fatal(err)
	}
	_ = client.SetReadDeadline(time.Now().Add(3 * time.Second))
	out := make([]byte, 32)
	on, err := client.Read(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(out[:on]) != "world" {
		t.Fatalf("got %q", out[:on])
	}
}
