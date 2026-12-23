package transport

import (
	"context"
	"fmt"
	"net"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

// PacketConn 是一个数据报套接字。它同时提供面向连接的
// Read/Write 和面向地址的 ReadFrom/WriteTo：已连接的套接字
// 使用 Read/Write，监听套接字使用 ReadFrom/WriteTo。
type PacketConn interface {
	net.PacketConn
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	RemoteAddr() net.Addr
}

// PacketTransport 是一种数据报协议的监听和拨号实现。
// 它与流式的 Transport 分开，避免把 sendto/recvfrom 塞进
// 只需要 Session/Stream 的协议里。
type PacketTransport interface {
	Protocol() string
	ListenPacket(addr string) (PacketConn, error)
	DialPacket(ctx context.Context, addr string) (PacketConn, error)
}

// ForPacket 返回数据报协议对应的传输实现。
func ForPacket(protocol string) (PacketTransport, error) {
	switch protocol {
	case types.NetworkUDP:
		return udpPacketTransport{}, nil
	default:
		return nil, fmt.Errorf("unknown packet transport %q", protocol)
	}
}

type udpPacketTransport struct{}

// Protocol 返回 udp。
func (udpPacketTransport) Protocol() string { return types.NetworkUDP }

// ListenPacket 在 addr 上启动 UDP 监听套接字。
func (udpPacketTransport) ListenPacket(addr string) (PacketConn, error) {
	conn, err := net.ListenPacket(types.NetworkUDP, addr)
	if err != nil {
		return nil, err
	}
	udp, ok := conn.(*net.UDPConn)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("udp listener returned %T", conn)
	}
	return udp, nil
}

// DialPacket 拨号一个已连接的 UDP 套接字。
func (udpPacketTransport) DialPacket(ctx context.Context, addr string) (PacketConn, error) {
	d := net.Dialer{}
	conn, err := d.DialContext(ctx, types.NetworkUDP, addr)
	if err != nil {
		return nil, err
	}
	udp, ok := conn.(*net.UDPConn)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("udp dial returned %T", conn)
	}
	return udp, nil
}

// 编译期确认 UDP 实现满足数据报接口。
var (
	_ PacketTransport = udpPacketTransport{}
	_ PacketConn      = (*net.UDPConn)(nil)
)
