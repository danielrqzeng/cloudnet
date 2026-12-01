package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/session"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

// Config points the SDK at a local proxy ingress and endpoint control socket.
type Config struct {
	// NodeID is the destination node id for Dial/Listen calls.
	NodeID uint32
	// ProxyIngress is the local proxy ingress address.
	ProxyIngress string
	// ProxyIngresses are additional first-hop candidates.
	ProxyIngresses []string
	// ControlSocket is the endpoint HTTP/JSON control UDS.
	ControlSocket string
	// SessionSink optionally receives session telemetry.
	SessionSink session.Sink
	// SessionKey is an optional end-to-end PSK.
	SessionKey []byte
	// EndpointPublicKey is the endpoint X25519 public key.
	EndpointPublicKey []byte
	// EndpointSigningKey is one endpoint Ed25519 key.
	EndpointSigningKey []byte
	// EndpointSigningKeys are additional endpoint Ed25519 keys.
	EndpointSigningKeys [][]byte
	// EmbedSigningKey is this client's Ed25519 key.
	EmbedSigningKey []byte
	// KeyBundleURL fetches trusted keys from mgr.
	KeyBundleURL string
	// KeyWatchURL streams key revocations from mgr.
	KeyWatchURL string
	// Now is the wall-clock source for packet timestamps. Nil uses time.Now.
	Now func() time.Time
}

// Node is the embed SDK client. The data plane is raw sockets; the control
// plane is HTTP/JSON over a Unix socket so SDKs in any language can talk to
// the same agent.
type Node struct {
	cfg        Config
	httpClient *http.Client
	baseURL    string
}

// New creates an embed SDK client.
func New(cfg Config) (*Node, error) {
	if cfg.ProxyIngress == "" && cfg.ControlSocket == "" {
		return nil, fmt.Errorf("proxy ingress or control socket is required")
	}
	n := &Node{cfg: cfg}
	if cfg.ControlSocket != "" {
		socket := cfg.ControlSocket
		tr := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", socket)
			},
		}
		n.httpClient = &http.Client{Transport: tr, Timeout: 30 * time.Second}
		n.baseURL = "http://cloudnet-endpoint"
	}
	return n, nil
}

func (n *Node) post(ctx context.Context, path string, in, out any) error {
	if n.httpClient == nil {
		return fmt.Errorf("control socket is not configured")
	}
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.baseURL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("endpoint control: %s: %s", resp.Status, msg)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Listen asks the local endpoint to bind an external TCP port and deliver
// accepted connections over a Unix socket.
func (n *Node) Listen(ctx context.Context, scheme, addr string) (net.Listener, error) {
	dir, err := os.MkdirTemp("", "cloudnet-embed-*")
	if err != nil {
		return nil, err
	}
	dataSocket := dir + "/data.sock"
	dataLn, err := net.Listen("unix", dataSocket)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	var resp struct {
		Addr    string `json:"addr"`
		LeaseID string `json:"lease_id"`
	}
	if err := n.post(ctx, "/v1/listen", map[string]string{
		"scheme": scheme, "addr": addr, "data_socket": dataSocket,
	}, &resp); err != nil {
		_ = dataLn.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	pa, err := net.ResolveTCPAddr("tcp", resp.Addr)
	if err != nil {
		_ = dataLn.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	release := func() error {
		return n.post(context.Background(), "/v1/release", map[string]string{"lease_id": resp.LeaseID}, nil)
	}
	return &leaseListener{ln: dataLn, addr: pa, dir: dir, release: release}, nil
}

type leaseListener struct {
	ln        net.Listener
	addr      net.Addr
	dir       string
	release   func() error
	closeOnce sync.Once
}

// Accept waits for the next leased connection.
func (l *leaseListener) Accept() (net.Conn, error) {
	c, err := l.ln.Accept()
	if err != nil {
		return nil, err
	}
	var id [4]byte
	if _, err := io.ReadFull(c, id[:]); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// Close closes the lease listener.
func (l *leaseListener) Close() error {
	var err error
	l.closeOnce.Do(func() {
		if l.release != nil {
			_ = l.release()
		}
		err = l.ln.Close()
		_ = os.RemoveAll(l.dir)
	})
	return err
}

// Addr returns the advertised listen address.
func (l *leaseListener) Addr() net.Addr { return l.addr }

// Dial opens a reliable overlay connection to nodeID:port.
func (n *Node) Dial(ctx context.Context, nodeID uint32, port uint16) (net.Conn, error) {
	if n.cfg.ProxyIngress == "" {
		return nil, fmt.Errorf("proxy ingress is not configured")
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", n.cfg.ProxyIngress)
	if err != nil {
		return nil, err
	}
	open := tunnel.Frame{
		Type:    tunnel.TypeOpen,
		Session: uint64(time.Now().UnixNano()),
		DstNode: nodeID,
		Payload: tunnel.PortPayload(port),
	}
	if err := tunnel.WriteFrame(conn, open); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// Close releases SDK resources.
func (n *Node) Close() error {
	if n.httpClient != nil {
		n.httpClient.CloseIdleConnections()
	}
	return nil
}
