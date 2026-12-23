package transport

import (
	"context"
	"testing"
	"time"
)

// TestUDPPacketTransport 验证监听、拨号、ReadFrom/WriteTo 和
// 已连接套接字的 Read/Write 都通过统一接口工作。
func TestUDPPacketTransport(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	tr, err := ForPacket("udp")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := tr.ListenPacket("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	cli, err := tr.DialPacket(ctx, srv.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	if _, err := cli.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	_ = srv.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, from, err := srv.ReadFrom(buf)
	if err != nil {
		t.Fatal(err)
	}
	if string(buf[:n]) != "ping" {
		t.Fatalf("got %q", buf[:n])
	}

	if _, err := srv.WriteTo([]byte("pong"), from); err != nil {
		t.Fatal(err)
	}
	_ = cli.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err = cli.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if string(buf[:n]) != "pong" {
		t.Fatalf("got %q", buf[:n])
	}
}

// TestForPacketRejectsStreamProtocol 确认数据报工厂不会把
// tcp/quic/ws 误当成数据报协议。
func TestForPacketRejectsStreamProtocol(t *testing.T) {
	if _, err := ForPacket("tcp"); err == nil {
		t.Fatal("expected error for tcp")
	}
}
