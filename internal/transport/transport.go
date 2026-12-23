// Package transport 是服务层使用的传输抽象。
//
// 流式协议使用 Transport/Listener/Session/Stream；数据报协议使用
// PacketTransport/PacketConn。两类接口分开，调用方按角色取用，
// 不需要为不支持的语义实现空方法。
//
// tunnel 包只保留线路格式；具体协议的连接、TLS 和流实现放在本包。
package transport

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

// Stream 是一条双向字节流（QUIC 流、TLS/TCP 连接或 WebSocket 连接）。
type Stream interface {
	io.ReadWriteCloser
}

// Linker 向一个对端打开流。QUIC 链路是多路复用的；TCP 和
// WebSocket 链路为每条流创建一个连接。
type Linker interface {
	Open(ctx context.Context) (Stream, error)
	Close() error
}

// Session 是一个已建立的入站或出站传输会话。QUIC 会话可以
// 接受多条流；TCP/WS 默认只有一条流，embed 使用 CNMUX 子协议
// 时也可以承载多条流。
type Session interface {
	AcceptStream(ctx context.Context) (Stream, error)
	Close() error
}

// Multiplexed 表示一个既可接受流又能主动打开流的会话，
// 对应 QUIC 连接。
type Multiplexed interface {
	Session
	Linker
}

// Listener 接受某种协议的入站会话。
type Listener interface {
	Accept(ctx context.Context) (Session, error)
	Addr() net.Addr
	Close() error
}

// Transport 是一种协议的监听和拨号实现。
type Transport interface {
	Protocol() string
	Listen(addr string, tlsConf *tls.Config) (Listener, error)
	Dial(ctx context.Context, addr string, tlsConf *tls.Config) (Linker, error)
}

// singleSession 把面向单条流的连接适配成只产生一条流的 Session。
type singleSession struct {
	stream Stream
	used   bool
}

// NewSingleSession 包装一个单流连接。
func NewSingleSession(stream Stream) Session {
	return &singleSession{stream: stream}
}

// AcceptStream 第一次返回底层流，之后返回 io.EOF。
func (s *singleSession) AcceptStream(context.Context) (Stream, error) {
	if s.used {
		return nil, io.EOF
	}
	s.used = true
	return s.stream, nil
}

// Close 关闭底层连接。
func (s *singleSession) Close() error {
	return s.stream.Close()
}

// For 返回协议对应的传输实现。
func For(protocol string) (Transport, error) {
	switch protocol {
	case types.TransportQUIC:
		return quicTransport{}, nil
	case types.TransportTCP:
		return tcpTransport{}, nil
	case types.TransportWS:
		return wsTransport{}, nil
	default:
		return nil, fmt.Errorf("unknown transport %q", protocol)
	}
}

type quicTransport struct{}

// Protocol 返回 quic。
func (quicTransport) Protocol() string { return types.TransportQUIC }

// Listen 启动 QUIC 监听器。
func (quicTransport) Listen(addr string, tlsConf *tls.Config) (Listener, error) {
	return Listen(addr, tlsConf)
}

// Dial 打开一条 QUIC 会话。
func (quicTransport) Dial(ctx context.Context, addr string, tlsConf *tls.Config) (Linker, error) {
	return Dial(ctx, addr, tlsConf)
}

type tcpTransport struct{}

// Protocol 返回 tcp。
func (tcpTransport) Protocol() string { return types.TransportTCP }

// Listen 启动 TLS/TCP 监听器。
func (tcpTransport) Listen(addr string, tlsConf *tls.Config) (Listener, error) {
	return ListenTCP(addr, tlsConf)
}

// Dial 创建 TLS/TCP 拨号器。
func (tcpTransport) Dial(_ context.Context, addr string, tlsConf *tls.Config) (Linker, error) {
	return DialTCP(addr, tlsConf)
}

type wsTransport struct{}

// Protocol 返回 ws。
func (wsTransport) Protocol() string { return types.TransportWS }

// Listen 启动 WebSocket 监听器。
func (wsTransport) Listen(addr string, tlsConf *tls.Config) (Listener, error) {
	return ListenWS(addr, tlsConf)
}

// Dial 创建 WebSocket 拨号器。
func (wsTransport) Dial(_ context.Context, addr string, tlsConf *tls.Config) (Linker, error) {
	return DialWS(addr, tlsConf), nil
}

// 编译期确认各协议实现满足服务层接口。
var (
	_ Transport = quicTransport{}
	_ Transport = tcpTransport{}
	_ Transport = wsTransport{}

	_ Listener = (*QUICListener)(nil)
	_ Listener = (*TCPListener)(nil)
	_ Listener = (*WSListener)(nil)

	_ Session     = (*QUICSession)(nil)
	_ Session     = (*singleSession)(nil)
	_ Multiplexed = (*QUICSession)(nil)
)
