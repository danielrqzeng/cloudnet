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

// Config 将 SDK 指向本地代理入口和端点控制套接字。
type Config struct {
	// NodeID 是 Dial/Listen 调用的目的节点 ID。
	NodeID uint32
	// ProxyIngress 是本地代理入口地址。
	ProxyIngress string
	// ProxyIngresses 是额外的首跳候选地址。
	ProxyIngresses []string
	// ControlSocket 是端点的 HTTP/JSON 控制 UDS。
	ControlSocket string
	// SessionSink 可选地接收会话遥测数据。
	SessionSink session.Sink
	// SessionKey 是可选的端到端 PSK。
	SessionKey []byte
	// EndpointPublicKey 是端点的 X25519 公钥。
	EndpointPublicKey []byte
	// EndpointSigningKey 是一个端点 Ed25519 密钥。
	EndpointSigningKey []byte
	// EndpointSigningKeys 是额外的端点 Ed25519 密钥。
	EndpointSigningKeys [][]byte
	// EmbedSigningKey 是本客户端的 Ed25519 密钥。
	EmbedSigningKey []byte
	// KeyBundleURL 从 mgr 获取受信任的密钥。
	KeyBundleURL string
	// KeyWatchURL 从 mgr 流式接收密钥吊销信息。
	KeyWatchURL string
	// Now 是报文时间戳的墙钟时间源。为 nil 时使用 time.Now。
	Now func() time.Time
}

// Node 是 embed SDK 客户端。数据平面使用原始套接字；控制
// 平面是通过 Unix 套接字的 HTTP/JSON，因此任何语言的 SDK 都能
// 与同一套端点代理通信。
type Node struct {
	cfg        Config
	httpClient *http.Client
	baseURL    string
}

// New 创建 embed SDK 客户端。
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

// Listen 请求本地端点绑定一个外部 TCP 端口，并通过 Unix
// 套接字投递已接受的连接。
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

// Accept 等待下一个租约连接。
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

// Close 关闭租约监听器。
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

// Addr 返回对外公布的监听地址。
func (l *leaseListener) Addr() net.Addr { return l.addr }

// Dial 打开到 nodeID:port 的可靠 overlay 连接。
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

// Close 释放 SDK 资源。
func (n *Node) Close() error {
	if n.httpClient != nil {
		n.httpClient.CloseIdleConnections()
	}
	return nil
}
