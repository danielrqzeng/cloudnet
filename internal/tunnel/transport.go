package tunnel

import (
	"context"
	"crypto/tls"
	"io"
	"net"
)

// Stream is one bidirectional byte stream (QUIC stream or TLS/TCP conn).
type Stream interface {
	io.ReadWriteCloser
}

// Linker opens streams to one peer. QUIC links are multiplexed; TCP links
// create one TLS connection per stream.
type Linker interface {
	Open(ctx context.Context) (Stream, error)
	Close() error
}

// TCPLink dials a peer over TLS/TCP, one connection per stream.
type TCPLink struct {
	addr string
	tls  *tls.Config
}

func DialTCP(addr string, tlsConf *tls.Config) (*TCPLink, error) {
	return &TCPLink{addr: addr, tls: tlsConf}, nil
}

func (l *TCPLink) Open(ctx context.Context) (Stream, error) {
	d := &tls.Dialer{Config: l.tls}
	conn, err := d.DialContext(ctx, "tcp", l.addr)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func (l *TCPLink) Close() error { return nil }

// TCPListener accepts TLS/TCP connections; each connection is one stream.
type TCPListener struct {
	ln net.Listener
}

func ListenTCP(addr string, tlsConf *tls.Config) (*TCPListener, error) {
	ln, err := tls.Listen("tcp", addr, tlsConf)
	if err != nil {
		return nil, err
	}
	return &TCPListener{ln: ln}, nil
}

func WrapTCPListener(ln net.Listener) *TCPListener { return &TCPListener{ln: ln} }

func (l *TCPListener) Addr() net.Addr { return l.ln.Addr() }
func (l *TCPListener) Close() error   { return l.ln.Close() }

func (l *TCPListener) Accept(ctx context.Context) (Stream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return l.ln.Accept()
}
