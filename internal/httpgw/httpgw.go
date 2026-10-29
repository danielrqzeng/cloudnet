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

	"github.com/yourorg/cloudnet/internal/tunnel"
)

type Route struct {
	Host       string
	PathPrefix string
	Node       uint32
	Port       uint16
}

type Config struct {
	ListenAddr   string
	ProxyIngress string
	Routes       []Route
	DefaultNode  uint32
	DefaultPort  uint16
	TLSCertFile  string
	TLSKeyFile   string
}

type Gateway struct {
	cfg Config
	mu  sync.Mutex
	ln  net.Listener
}

func New(cfg Config) *Gateway { return &Gateway{cfg: cfg} }

func (g *Gateway) Addr() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ln == nil {
		return ""
	}
	return g.ln.Addr().String()
}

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

func (g *Gateway) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

func (b *connBody) Close() error {
	var err error
	b.once.Do(func() { err = b.conn.Close() })
	return err
}
