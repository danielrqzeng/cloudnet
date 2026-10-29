package embed

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/yourorg/cloudnet/internal/tunnel"
	pb "github.com/yourorg/cloudnet/pkg/cloudnetpb/cloudnet/v1"
)

// Config points the SDK at a local proxy ingress.
type Config struct {
	NodeID        uint32
	ProxyIngress  string
	ControlSocket string
}

// Node is a minimal M0 embed client. It can open overlay streams to a node
// and a port; Listen is deferred to M1 (port leases).
type Node struct {
	cfg    Config
	conn   *grpc.ClientConn
	client pb.AgentClient
}

func New(cfg Config) (*Node, error) {
	if cfg.ProxyIngress == "" && cfg.ControlSocket == "" {
		return nil, fmt.Errorf("proxy ingress or control socket is required")
	}
	n := &Node{cfg: cfg}
	if cfg.ControlSocket != "" {
		conn, err := grpc.NewClient("unix://"+cfg.ControlSocket, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			return nil, err
		}
		n.conn = conn
		n.client = pb.NewAgentClient(conn)
	}
	return n, nil
}

// Listen asks the local endpoint to bind an external TCP port and deliver
// accepted connections back over a Unix socket.
func (n *Node) Listen(ctx context.Context, scheme, addr string) (net.Listener, error) {
	if n.client == nil {
		return nil, fmt.Errorf("control socket is not configured")
	}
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
	resp, err := n.client.Listen(ctx, &pb.ListenRequest{
		Scheme: scheme, Addr: addr, DataSocket: dataSocket,
	})
	if err != nil {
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
	return &leaseListener{ln: dataLn, addr: pa, dir: dir, client: n.client, leaseID: resp.LeaseId}, nil
}

type leaseListener struct {
	ln        net.Listener
	addr      net.Addr
	dir       string
	client    pb.AgentClient
	leaseID   string
	closeOnce sync.Once
}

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

func (l *leaseListener) Close() error {
	var err error
	l.closeOnce.Do(func() {
		if l.client != nil && l.leaseID != "" {
			_, _ = l.client.Release(context.Background(), &pb.ReleaseRequest{LeaseId: l.leaseID})
		}
		err = l.ln.Close()
		_ = os.RemoveAll(l.dir)
	})
	return err
}

func (l *leaseListener) Addr() net.Addr { return l.addr }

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

func (n *Node) Close() error {
	if n.conn != nil {
		return n.conn.Close()
	}
	return nil
}
