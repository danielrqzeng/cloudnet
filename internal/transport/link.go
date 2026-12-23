package transport

import (
	"context"
	"crypto/tls"
	"net"
)

// TCPLink 通过 TLS/TCP 拨号对端，每条流一个连接。
type TCPLink struct {
	addr string
	tls  *tls.Config
}

// DialTCP 为对端创建一个 TLS/TCP 链路器。
func DialTCP(addr string, tlsConf *tls.Config) (*TCPLink, error) {
	return &TCPLink{
		addr: addr,
		tls:  tlsConf,
	}, nil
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

// Accept 接受一条 TLS/TCP 连接并包装成单流会话。
func (l *TCPListener) Accept(ctx context.Context) (Session, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		conn, err := l.ln.Accept()
		if err != nil {
			return nil, err
		}
		session, err := DetectMux(conn)
		if err != nil {
			_ = conn.Close()
			continue
		}
		return session, nil
	}
}

// DialMuxTCP 建立一条 TLS/TCP 连接，并在其上建立 mux 会话。
func DialMuxTCP(ctx context.Context, addr string, tlsConf *tls.Config) (*MuxSession, error) {
	d := &tls.Dialer{Config: tlsConf}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	mux, err := NewMuxSession(conn, true)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return mux, nil
}
