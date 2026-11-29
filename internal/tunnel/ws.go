package tunnel

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

// WSListener accepts WebSocket connections; each connection is one stream.
type WSListener struct {
	ln      net.Listener
	srv     *http.Server
	streams chan Stream
	done    chan struct{}
}

func ListenWS(addr string, tlsConf *tls.Config) (*WSListener, error) {
	cfg := tlsConf.Clone()
	cfg.NextProtos = []string{"http/1.1"}
	ln, err := tls.Listen("tcp", addr, cfg)
	if err != nil {
		return nil, err
	}
	l := &WSListener{
		ln:      ln,
		streams: make(chan Stream, 128),
		done:    make(chan struct{}),
	}
	mux := http.NewServeMux()
	mux.HandleFunc(types.WSPath, l.handle)
	l.srv = &http.Server{Handler: mux}
	go func() { _ = l.srv.Serve(ln) }()
	return l, nil
}

func (l *WSListener) handle(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{types.WSSubprotocol},
	})
	if err != nil {
		return
	}
	conn := websocket.NetConn(context.Background(), c, websocket.MessageBinary)
	select {
	case l.streams <- conn:
	case <-l.done:
		_ = conn.Close()
	}
}

func (l *WSListener) Accept(ctx context.Context) (Stream, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-l.done:
		return nil, fmt.Errorf("websocket listener closed")
	case s := <-l.streams:
		return s, nil
	}
}

func (l *WSListener) Addr() net.Addr { return l.ln.Addr() }

func (l *WSListener) Close() error {
	close(l.done)
	_ = l.srv.Close()
	return l.ln.Close()
}

// WSLink dials one WebSocket connection per Open.
type WSLink struct {
	addr string
	tls  *tls.Config
}

func DialWS(addr string, tlsConf *tls.Config) *WSLink {
	return &WSLink{addr: addr, tls: tlsConf}
}

func (l *WSLink) Open(ctx context.Context) (Stream, error) {
	cfg := l.tls.Clone()
	cfg.NextProtos = []string{"http/1.1"}
	client := &http.Client{
		Transport: &http.Transport{TLSClientConfig: cfg},
		Timeout:   10 * time.Second,
	}
	c, _, err := websocket.Dial(ctx, "wss://"+l.addr+types.WSPath, &websocket.DialOptions{
		HTTPClient:   client,
		Subprotocols: []string{types.WSSubprotocol},
	})
	if err != nil {
		return nil, err
	}
	return websocket.NetConn(ctx, c, websocket.MessageBinary), nil
}

func (l *WSLink) Close() error { return nil }
