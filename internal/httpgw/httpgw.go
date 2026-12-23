package httpgw

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

// Route 将 HTTP 主机/路径映射到覆盖网络节点和端口。
type Route struct {
	// Host 是可选的请求主机名。
	Host string
	// PathPrefix 是可选的路径前缀。
	PathPrefix string
	// Node 是目标节点 id。
	Node uint32
	// Port 是目标服务端口。
	Port uint16
}

// Config 包含 HTTP 网关选项。
type Config struct {
	// ListenAddr 是 HTTP 入口地址。
	ListenAddr string
	// ProxyIngress 是本地代理入口。
	ProxyIngress string
	// TLSClient 连接 internalTraffic TCP 监听时使用的 mTLS 配置。
	TLSClient *tls.Config
	// Routes 是显式的主机/路径映射。
	Routes []Route
	// DefaultNode 和 DefaultPort 在无路由匹配时使用。
	DefaultNode uint32
	DefaultPort uint16
	// TLSCertFile 和 TLSKeyFile 启用 HTTPS。
	TLSCertFile string
	TLSKeyFile  string
	// MaxBodyBytes 限制请求体大小；零表示不限制。
	MaxBodyBytes int64
	// UpstreamTimeout 限制覆盖网络请求的时长。
	UpstreamTimeout time.Duration
	// RequestsPerSec 和 Burst 配置限流。
	RequestsPerSec float64
	Burst          int
}

// Gateway 是 HTTP L7 入口。
type Gateway struct {
	cfg     Config
	mu      sync.Mutex
	ln      net.Listener
	limiter *rate.Limiter
}

// New 创建一个 HTTP 网关。
func New(cfg Config) *Gateway {
	g := &Gateway{cfg: cfg}
	if cfg.RequestsPerSec > 0 {
		burst := cfg.Burst
		if burst <= 0 {
			burst = 1
		}
		g.limiter = rate.NewLimiter(rate.Limit(cfg.RequestsPerSec), burst)
	}
	return g
}

// Addr 返回已绑定的监听地址。
func (g *Gateway) Addr() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ln == nil {
		return ""
	}
	return g.ln.Addr().String()
}

// Run 启动 HTTP 网关并阻塞直到停止。
func (g *Gateway) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", g.cfg.ListenAddr)
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.ln = ln
	g.mu.Unlock()
	srv := &http.Server{Handler: g.Handler()}
	go func() {
		<-ctx.Done()
		_ = srv.Shutdown(context.Background())
	}()
	if g.cfg.TLSCertFile != "" {
		err = srv.ServeTLS(ln, g.cfg.TLSCertFile, g.cfg.TLSKeyFile)
	} else {
		err = srv.Serve(ln)
	}
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

// ParseRoute 解析 host/path=node:port，例如 app.example.com/=2:8080。
func ParseRoute(s string) (Route, error) {
	left, right, ok := strings.Cut(s, "=")
	if !ok {
		return Route{}, fmt.Errorf("route must be host/path=node:port")
	}
	host, path, _ := strings.Cut(left, "/")
	path = "/" + path
	var node uint32
	var port uint16
	if _, err := fmt.Sscanf(right, "%d:%d", &node, &port); err != nil || node == 0 || port == 0 {
		return Route{}, fmt.Errorf("invalid route target %q", right)
	}
	return Route{
		Host:       host,
		PathPrefix: path,
		Node:       node,
		Port:       port,
	}, nil
}

func (g *Gateway) match(r *http.Request) (Route, bool) {
	var best Route
	found := false
	for _, route := range g.cfg.Routes {
		if route.Host != "" && !hostMatch(route.Host, r.Host) {
			continue
		}
		if route.PathPrefix != "" && !strings.HasPrefix(r.URL.Path, route.PathPrefix) {
			continue
		}
		if !found || len(route.PathPrefix) > len(best.PathPrefix) {
			best, found = route, true
		}
	}
	if found {
		return best, true
	}
	if g.cfg.DefaultPort != 0 {
		return Route{
			Node: g.cfg.DefaultNode,
			Port: g.cfg.DefaultPort,
		}, true
	}
	return Route{}, false
}

func hostMatch(pattern, host string) bool {
	host = strings.Split(host, ":")[0]
	if strings.HasPrefix(pattern, "*.") {
		return strings.HasSuffix(host, pattern[1:])
	}
	return pattern == host
}

// Handler 返回网关的 HTTP 处理器。
func (g *Gateway) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/cloudnet/system/healthz" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok\n"))
			return
		}
		if g.limiter != nil && !g.limiter.Allow() {
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		if g.cfg.MaxBodyBytes > 0 {
			if r.ContentLength > g.cfg.MaxBodyBytes {
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, g.cfg.MaxBodyBytes)
		}
		if g.cfg.UpstreamTimeout > 0 {
			ctx, cancel := context.WithTimeout(r.Context(), g.cfg.UpstreamTimeout)
			defer cancel()
			r = r.WithContext(ctx)
		}
		route, ok := g.match(r)
		if !ok {
			http.Error(w, "no route", http.StatusNotFound)
			return
		}
		host := r.Host
		rp := &httputil.ReverseProxy{
			Director: func(req *http.Request) {
				req.URL.Scheme = "http"
				req.URL.Host = "overlay"
				req.Host = host
			},
			Transport: &overlayTransport{
				ingress: g.cfg.ProxyIngress,
				tls:     g.cfg.TLSClient,
				node:    route.Node,
				port:    route.Port,
			},
		}
		rp.ServeHTTP(w, r)
	})
}

type overlayTransport struct {
	ingress string
	tls     *tls.Config
	node    uint32
	port    uint16
}

// RoundTrip 通过覆盖网络转发一个请求。
func (t *overlayTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	d := &net.Dialer{Timeout: 5 * time.Second}
	var conn net.Conn
	var err error
	if t.tls != nil {
		conn, err = tls.DialWithDialer(d, "tcp", t.ingress, t.tls)
	} else {
		conn, err = d.Dial("tcp", t.ingress)
	}
	if err != nil {
		return nil, err
	}
	open := tunnel.Frame{
		Type:    tunnel.TypeOpen,
		Session: uint64(time.Now().UnixNano()),
		DstNode: t.node,
		Payload: tunnel.PortPayload(t.port),
	}
	if err := tunnel.WriteFrame(conn, open); err != nil {
		_ = conn.Close()
		return nil, err
	}
	req.Close = true
	if err := req.Write(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	resp.Request = req
	resp.Body = &connBody{
		Reader: br,
		conn:   conn,
	}
	return resp, nil
}

type connBody struct {
	io.Reader
	conn net.Conn
	once sync.Once
}

// Close 关闭底层覆盖网络连接。
func (b *connBody) Close() error {
	var err error
	b.once.Do(func() { err = b.conn.Close() })
	return err
}
