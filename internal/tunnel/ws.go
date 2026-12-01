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

// WSListener 接受 WebSocket 连接；每个连接就是一条流。
// WSListener 在 TLS 上接受 WebSocket 流。
type WSListener struct {
	ln      net.Listener
	srv     *http.Server
	streams chan Stream
	done    chan struct{}
}

// ListenWS 启动 WebSocket 监听器。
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

// Accept 接受一条 WebSocket 流。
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

// Addr 返回监听器地址。
func (l *WSListener) Addr() net.Addr { return l.ln.Addr() }

// Close 停止监听器和 HTTP 服务。
func (l *WSListener) Close() error {
	close(l.done)
	_ = l.srv.Close()
	return l.ln.Close()
}

// WSLink 每次 Open 拨号一条 WebSocket 连接。
// WSLink 通过 WebSocket 拨号对端。
type WSLink struct {
	addr string
	tls  *tls.Config
}

// DialWS 创建 WebSocket 链路器。
func DialWS(addr string, tlsConf *tls.Config) *WSLink {
	return &WSLink{addr: addr, tls: tlsConf}
}

// Open 拨号一条 WebSocket 流。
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

// Close 是空操作；各条流拥有自己的 WebSocket 连接。
func (l *WSLink) Close() error { return nil }
