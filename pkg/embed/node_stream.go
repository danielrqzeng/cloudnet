package embed

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// NodeConn is a byte stream accepted by ListenNode. SourceNodeID is the
// peer-reported source node id; callers must authenticate business requests.
type NodeConn interface {
	net.Conn
	SourceNodeID() uint32
}

type nodeAddr string

func (a nodeAddr) Network() string { return "cloudnet-node" }
func (a nodeAddr) String() string  { return string(a) }

type nodeConn struct {
	stream transport.Stream
	source uint32
	ready  chan struct{}
}

func (c *nodeConn) waitReady() {
	if c.ready != nil {
		<-c.ready
	}
}

func (c *nodeConn) Read(p []byte) (int, error) {
	c.waitReady()
	return c.stream.Read(p)
}
func (c *nodeConn) Write(p []byte) (int, error) {
	c.waitReady()
	return c.stream.Write(p)
}
func (c *nodeConn) Close() error         { return c.stream.Close() }
func (c *nodeConn) LocalAddr() net.Addr  { return nodeAddr("node-local") }
func (c *nodeConn) RemoteAddr() net.Addr { return nodeAddr("node-remote") }
func (c *nodeConn) SourceNodeID() uint32 { return c.source }

type readDeadliner interface{ SetReadDeadline(time.Time) error }
type writeDeadliner interface{ SetWriteDeadline(time.Time) error }

func (c *nodeConn) SetDeadline(t time.Time) error {
	_ = c.SetReadDeadline(t)
	return c.SetWriteDeadline(t)
}
func (c *nodeConn) SetReadDeadline(t time.Time) error {
	if d, ok := c.stream.(readDeadliner); ok {
		return d.SetReadDeadline(t)
	}
	return nil
}
func (c *nodeConn) SetWriteDeadline(t time.Time) error {
	if d, ok := c.stream.(writeDeadliner); ok {
		return d.SetWriteDeadline(t)
	}
	return nil
}

type nodeListener struct {
	node      *Node
	accept    chan net.Conn
	done      chan struct{}
	closeOnce sync.Once
}

func (l *nodeListener) Accept() (net.Conn, error) {
	select {
	case <-l.done:
		return nil, net.ErrClosed
	default:
	}
	select {
	case c := <-l.accept:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *nodeListener) Close() error {
	l.closeOnce.Do(func() {
		close(l.done)
		l.node.mu.Lock()
		if l.node.nodeLn == l {
			l.node.nodeLn = nil
		}
		l.node.mu.Unlock()
		for {
			select {
			case c := <-l.accept:
				_ = c.Close()
			default:
				return
			}
		}
	})
	return nil
}
func (l *nodeListener) Addr() net.Addr { return nodeAddr("node-listener") }

func normalizeEmbedCatalog(cfg *Config) error {
	desc, tags, err := model.NormalizeCatalog(cfg.Description, cfg.TagList)
	if err != nil {
		return err
	}
	cfg.Description = desc
	cfg.TagList = tags
	return nil
}

func embedNodeIDPath(cfg Config) string {
	if strings.TrimSpace(cfg.NodeIDFile) != "" {
		return strings.TrimSpace(cfg.NodeIDFile)
	}
	if strings.TrimSpace(cfg.ControlTokenFile) != "" {
		return filepath.Join(filepath.Dir(cfg.ControlTokenFile), "node-id")
	}
	return ""
}

func loadEmbedNodeID(cfg *Config) error {
	path := embedNodeIDPath(*cfg)
	if path == "" {
		return fmt.Errorf("embed node id is required; set NodeIDFile or join first")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read embed node id: %w", err)
	}
	id, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 32)
	if err != nil || id == 0 {
		return fmt.Errorf("invalid embed node id in %s", path)
	}
	if err := types.ValidateNodeID(types.NodeTypeEmbed, uint32(id)); err != nil {
		return err
	}
	cfg.SelfNodeID = uint32(id)
	return nil
}

func (n *Node) ensureSelfNodeID() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.cfg.SelfNodeID != 0 {
		return nil
	}
	cfg := n.cfg
	if err := loadEmbedNodeID(&cfg); err != nil {
		return err
	}
	n.cfg.SelfNodeID = cfg.SelfNodeID
	return nil
}

// ListenNode creates an in-process listener for opaque byte streams from
// other embed nodes. It does not bind a port, create a gateway lease, or need
// externalTraffic.
func (n *Node) ListenNode() (net.Listener, error) {
	if err := n.ensureSelfNodeID(); err != nil {
		return nil, err
	}
	n.mu.Lock()
	if n.closing {
		n.mu.Unlock()
		return nil, net.ErrClosed
	}
	if n.nodeLn != nil {
		n.mu.Unlock()
		return nil, fmt.Errorf("node listener already active")
	}
	n.mu.Unlock()
	ctx, cancel := context.WithTimeout(n.runCtx, 5*time.Second)
	defer cancel()
	if err := n.ensureLink(ctx); err != nil {
		return nil, err
	}
	l := &nodeListener{node: n, accept: make(chan net.Conn, 64), done: make(chan struct{})}
	n.mu.Lock()
	if n.closing || n.nodeLn != nil {
		n.mu.Unlock()
		return nil, fmt.Errorf("node listener already active")
	}
	n.nodeLn = l
	n.mu.Unlock()
	return l, nil
}

func (n *Node) nodeListenerActive() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.nodeLn != nil
}

// DialNode opens an opaque reliable byte stream to another embed node. The
// only routing input is the destination node id; business framing is defined
// by the calling and target applications.
func (n *Node) DialNode(ctx context.Context, targetNodeID uint32) (net.Conn, error) {
	if err := n.ensureSelfNodeID(); err != nil {
		return nil, err
	}
	n.mu.Lock()
	self := n.cfg.SelfNodeID
	n.mu.Unlock()
	if self == 0 {
		return nil, fmt.Errorf("embed self node id is required for DialNode")
	}
	if targetNodeID == 0 || targetNodeID == self {
		return nil, fmt.Errorf("invalid target node id %d", targetNodeID)
	}
	if err := types.ValidateNodeID(types.NodeTypeEmbed, targetNodeID); err != nil {
		return nil, err
	}
	if err := n.ensureLink(ctx); err != nil {
		return nil, err
	}
	n.mu.Lock()
	link := n.link
	n.mu.Unlock()
	if link == nil {
		return nil, fmt.Errorf("embed edge link is not connected")
	}
	stream, err := link.Open(ctx)
	if err != nil {
		return nil, err
	}
	id := uint64(time.Now().UnixNano())
	if id == 0 {
		id = 1
	}
	if err := tunnel.WriteFrame(stream, tunnel.Frame{
		Type:    tunnel.TypeOpen,
		Session: id,
		SrcNode: self,
		DstNode: targetNodeID,
		Flags:   tunnel.FlagNodeCall,
	}); err != nil {
		_ = stream.Close()
		return nil, err
	}
	status, err := readNodeStatus(ctx, stream)
	if err != nil {
		_ = stream.Close()
		return nil, err
	}
	if status != 0 {
		_ = stream.Close()
		return nil, fmt.Errorf("target node %d rejected the node stream", targetNodeID)
	}
	return &nodeConn{stream: stream}, nil
}

func readNodeStatus(ctx context.Context, stream transport.Stream) (byte, error) {
	type result struct {
		b   byte
		err error
	}
	ch := make(chan result, 1)
	go func() {
		var buf [1]byte
		_, err := io.ReadFull(stream, buf[:])
		ch <- result{buf[0], err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return 0, r.err
		}
		return r.b, nil
	case <-ctx.Done():
		_ = stream.Close()
		return 0, ctx.Err()
	}
}

func (n *Node) handleNodeCall(stream transport.Stream, f tunnel.Frame) {
	n.mu.Lock()
	l := n.nodeLn
	n.mu.Unlock()
	if l == nil {
		_, _ = stream.Write([]byte{1})
		_ = stream.Close()
		return
	}
	conn := &nodeConn{stream: stream, source: f.SrcNode, ready: make(chan struct{})}
	select {
	case l.accept <- conn:
		if _, err := stream.Write([]byte{0}); err != nil {
			close(conn.ready)
			_ = conn.Close()
			return
		}
		close(conn.ready)
	case <-l.done:
		_, _ = stream.Write([]byte{1})
		_ = stream.Close()
	default:
		_, _ = stream.Write([]byte{1})
		_ = stream.Close()
	}
}

// GetEmbedList returns registered embed nodes and the sanitized online
// topology from the manager.
func (n *Node) GetEmbedList(ctx context.Context) (*EmbedList, error) {
	if n.controlClient == nil {
		return nil, fmt.Errorf("manager URL is required for GetEmbedList")
	}
	return n.controlClient.EmbedList(ctx)
}
