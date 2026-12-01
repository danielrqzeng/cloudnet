package httpgw

import (
	"bufio"
	"context"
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

// Route maps an HTTP host/path to an overlay node and port.
type Route struct {
	// Host is the optional request host.
	Host string
	// PathPrefix is the optional path prefix.
	PathPrefix string
	// Node is the destination node id.
	Node uint32
	// Port is the destination service port.
	Port uint16
}

// Config contains HTTP gateway options.
type Config struct {
	// ListenAddr is the HTTP ingress address.
	ListenAddr string
	// ProxyIngress is the local proxy ingress.
	ProxyIngress string
	// Routes are explicit host/path mappings.
	Routes []Route
	// DefaultNode and DefaultPort are used when no route matches.
	DefaultNode uint32
	DefaultPort uint16
	// TLSCertFile and TLSKeyFile enable HTTPS.
	TLSCertFile string
	TLSKeyFile  string
	// MaxBodyBytes limits request bodies; zero means unlimited.
	MaxBodyBytes int64
	// UpstreamTimeout bounds the overlay request.
	UpstreamTimeout time.Duration
	// RequestsPerSec and Burst configure rate limiting.
	RequestsPerSec float64
	Burst          int
}

// Gateway is the HTTP L7 ingress.
type Gateway struct {
	cfg     Config
	mu      sync.Mutex
	ln      net.Listener
	limiter *rate.Limiter
}

// New creates an HTTP gateway.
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

// Addr returns the bound listen address.
func (g *Gateway) Addr() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ln == nil {
		return ""
	}
	return g.ln.Addr().String()
}

// Run starts the HTTP gateway and blocks until it stops.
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

// ParseRoute parses host/path=node:port, e.g. app.example.com/=2:8080.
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
	return Route{Host: host, PathPrefix: path, Node: node, Port: port}, nil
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
		return Route{Node: g.cfg.DefaultNode, Port: g.cfg.DefaultPort}, true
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

// Handler returns the gateway HTTP handler.
func (g *Gateway) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/healthz" {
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
				node:    route.Node,
				port:    route.Port,
			},
		}
		rp.ServeHTTP(w, r)
	})
}

type overlayTransport struct {
	ingress string
	node    uint32
	port    uint16
}

// RoundTrip forwards one request through the overlay.
func (t *overlayTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	conn, err := net.DialTimeout("tcp", t.ingress, 5*time.Second)
	if err != nil {
		return nil, err
	}
	open := tunnel.Frame{
		Type: tunnel.TypeOpen, Session: uint64(time.Now().UnixNano()),
		DstNode: t.node, Payload: tunnel.PortPayload(t.port),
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
	resp.Body = &connBody{Reader: br, conn: conn}
	return resp, nil
}

type connBody struct {
	io.Reader
	conn net.Conn
	once sync.Once
}

// Close closes the underlying overlay connection.
func (b *connBody) Close() error {
	var err error
	b.once.Do(func() { err = b.conn.Close() })
	return err
}
