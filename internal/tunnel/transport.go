package tunnel

import (
	"context"
	"crypto/tls"
	"io"
	"net"
)

// Stream 是一条双向字节流（QUIC 流或 TLS/TCP 连接）。
type Stream interface {
	io.ReadWriteCloser
}

// Linker 向一个对端打开流。QUIC 链路是多路复用的；TCP 链路
// 为每条流创建一个 TLS 连接。
type Linker interface {
	Open(ctx context.Context) (Stream, error)
	Close() error
}

// TCPLink 通过 TLS/TCP 拨号对端，每条流一个连接。
type TCPLink struct {
	addr string
	tls  *tls.Config
}

// DialTCP 为对端创建一个 TLS/TCP 链路器。
func DialTCP(addr string, tlsConf *tls.Config) (*TCPLink, error) {
	return &TCPLink{addr: addr, tls: tlsConf}, nil
}

// Open 为一条流拨号一个 TLS 连接。
func (l *TCPLink) Open(ctx context.Context) (Stream, error) {
	d := &tls.Dialer{Config: l.tls}
	conn, err := d.DialContext(ctx, "tcp", l.addr)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

// Close 对拨号器是空操作；每条流拥有自己的连接。
func (l *TCPLink) Close() error { return nil }

// TCPListener 接受 TLS/TCP 连接；每个连接就是一条流。
// TCPListener 接受 TLS/TCP 流。
type TCPListener struct {
	ln net.Listener
}

// ListenTCP 启动 TLS/TCP 监听器。
func ListenTCP(addr string, tlsConf *tls.Config) (*TCPListener, error) {
	ln, err := tls.Listen("tcp", addr, tlsConf)
	if err != nil {
		return nil, err
	}
	return &TCPListener{ln: ln}, nil
}

// WrapTCPListener 适配已有的监听器。
func WrapTCPListener(ln net.Listener) *TCPListener { return &TCPListener{ln: ln} }

// Addr 返回监听器地址。
func (l *TCPListener) Addr() net.Addr { return l.ln.Addr() }

// Close 停止监听器。
func (l *TCPListener) Close() error { return l.ln.Close() }

// Accept 接受一条 TLS/TCP 流。
func (l *TCPListener) Accept(ctx context.Context) (Stream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return l.ln.Accept()
}
