package proxy

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/gateway"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/traffic"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

func keyPEM(t *testing.T, key *ecdsa.PrivateKey) []byte {
	t.Helper()
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{
		Type:  "EC PRIVATE KEY",
		Bytes: der,
	})
}

func certFor(t *testing.T, ca *pki.CA, id string) (certPEM, keyPEMBytes []byte) {
	t.Helper()
	key, csr, err := pki.NewCSR(id)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := ca.Issue(csr, id, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return cert, keyPEM(t, key)
}

func startEcho(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	return uint16(ln.Addr().(*net.TCPAddr).Port)
}

func startEndpointUDS(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ep.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				f, err := tunnel.ReadFrame(c)
				if err != nil {
					return
				}
				port, err := tunnel.ParsePort(f.Payload)
				if err != nil {
					return
				}
				backend, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
				if err != nil {
					return
				}
				defer backend.Close()
				bridge(c, backend)
			}()
		}
	}()
	return path
}

func udsDialer(sock string) func(uint16) (net.Conn, error) {
	return func(uint16) (net.Conn, error) {
		return net.Dial("unix", sock)
	}
}

func waitFor(t *testing.T, what string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func TestEdgeLinkReverseDelivery(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	pCert, pKey := certFor(t, ca, "proxy-1")
	eCert, eKey := certFor(t, ca, "endpoint-2")
	pServer, err := transport.ServerTLS(pCert, pKey, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}
	pClient, err := transport.ClientTLS(pCert, pKey, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}
	eClient, err := transport.ClientTLS(eCert, eKey, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}
	backendPort := startEcho(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	p := New(Config{
		NodeID:     1,
		ListenAddr: "127.0.0.1:0",
		ServerTLS:  pServer,
		ClientTLS:  pClient,
	})
	go func() { _ = p.Run(ctx) }()
	waitFor(t, "proxy listen", func() bool { return p.Addr() != "" })

	e := gateway.New(gateway.Config{
		NodeID:    2,
		TLSClient: eClient,
	})
	e.AddProxyTarget(p.Addr(), 1)
	go func() { _ = e.Run(ctx) }()
	waitFor(t, "endpoint edge link", func() bool { return e.ProxyLinkCount() > 0 })
	waitFor(t, "proxy edge link", func() bool { return p.PeerReadyFor(2) })

	link := p.linkFor(2)
	if link == nil {
		t.Fatal("missing edge link")
	}
	stream, err := link.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if err := tunnel.WriteFrame(stream, tunnel.Frame{
		Type:    tunnel.TypeOpen,
		Session: 7,
		DstNode: 2,
		Payload: tunnel.PortPayload(backendPort),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Write([]byte("edge")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(stream, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "edge" {
		t.Fatalf("got %q", buf)
	}
}

func TestForwardOpenToPeer(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	p1Cert, p1Key := certFor(t, ca, "proxy-1")
	p2Cert, p2Key := certFor(t, ca, "proxy-2")
	p1Server, err := transport.ServerTLS(p1Cert, p1Key, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}
	p1Client, err := transport.ClientTLS(p1Cert, p1Key, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}
	p2Server, err := transport.ServerTLS(p2Cert, p2Key, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}
	p2Client, err := transport.ClientTLS(p2Cert, p2Key, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}

	backendPort := startEcho(t)
	epSock := startEndpointUDS(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	p2 := New(Config{
		NodeID: 2,
		Listeners: []traffic.Listener{{
			Protocol: "quic",
			Addr:     "127.0.0.1:0",
		}},
		ListenConfigured: true,
		LocalDial:        udsDialer(epSock),
		ServerTLS:        p2Server,
		ClientTLS:        p2Client,
	})
	go func() { _ = p2.Run(ctx) }()
	waitFor(t, "p2 listen", func() bool { return p2.Addr() != "" })

	p1 := New(Config{
		NodeID: 1,
		Listeners: []traffic.Listener{
			{
				Protocol: "quic",
				Addr:     "127.0.0.1:0",
			},
			{
				Protocol: "tcp",
				Addr:     "127.0.0.1:0",
			},
		},
		ListenConfigured: true,
		Peers:            map[uint32]string{2: p2.Addr()},
		ServerTLS:        p1Server,
		ClientTLS:        p1Client,
	})
	go func() { _ = p1.Run(ctx) }()
	waitFor(t, "p1 listen", func() bool { return p1.TCPAddr() != "" })
	waitFor(t, "p1 peer", func() bool { return p1.peerLink() != nil })

	link, err := transport.DialTCP(p1.TCPAddr(), p1Client)
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	conn, err := link.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := tunnel.WriteFrame(conn, tunnel.Frame{
		Type:    tunnel.TypeOpen,
		Session: 1,
		DstNode: 2,
		Payload: tunnel.PortPayload(backendPort),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("got %q", buf)
	}
}

func TestProxyRejectsMismatchedPeerID(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	p1Cert, p1Key := certFor(t, ca, "proxy-1")
	p2Cert, p2Key := certFor(t, ca, "proxy-2")
	p1Server, err := transport.ServerTLS(p1Cert, p1Key, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}
	p1Client, err := transport.ClientTLS(p1Cert, p1Key, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}
	p2Server, err := transport.ServerTLS(p2Cert, p2Key, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}
	p2Client, err := transport.ClientTLS(p2Cert, p2Key, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p2 := New(Config{
		NodeID:     2,
		ListenAddr: "127.0.0.1:0",
		ServerTLS:  p2Server,
		ClientTLS:  p2Client,
	})
	go func() { _ = p2.Run(ctx) }()
	waitFor(t, "p2 listen", func() bool { return p2.Addr() != "" })

	p1 := New(Config{
		NodeID:     1,
		ListenAddr: "127.0.0.1:0",
		ServerTLS:  p1Server,
		ClientTLS:  p1Client,
	})
	go func() { _ = p1.Run(ctx) }()
	waitFor(t, "p1 listen", func() bool { return p1.Addr() != "" })
	p1.AddPeerCandidates(99, []Candidate{{
		Addr:      p2.Addr(),
		Transport: "quic",
		Scope:     "private",
	}})
	time.Sleep(300 * time.Millisecond)
	if p1.linkFor(99) != nil {
		t.Fatal("proxy accepted a peer that returned a different node ID")
	}
}

func TestProxyStartsAllInternalTrafficListeners(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	cert, key := certFor(t, ca, "proxy-1")
	server, err := transport.ServerTLS(cert, key, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}
	client, err := transport.ClientTLS(cert, key, ca.CertPEM)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := New(Config{
		NodeID:           1,
		ListenConfigured: true,
		Listeners: []traffic.Listener{
			{
				Protocol: types.NetworkTCP,
				Addr:     "127.0.0.1:0",
			},
			{
				Protocol: types.TransportQUIC,
				Addr:     "127.0.0.1:0",
			},
			{
				Protocol: types.TransportWS,
				Addr:     "127.0.0.1:0",
			},
		},
		ServerTLS: server,
		ClientTLS: client,
	})
	go func() { _ = p.Run(ctx) }()
	waitFor(t, "tcp/quic listener", func() bool { return p.Addr() != "" })
	waitFor(t, "ws listener", func() bool { return p.WSAddr() != "" })
}

func TestProxyOutOnlyStartsWithoutListeners(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := New(Config{
		NodeID:           1,
		ListenConfigured: true,
	})
	go func() { _ = p.Run(ctx) }()
	time.Sleep(100 * time.Millisecond)
	if p.Addr() != "" {
		t.Fatalf("out-only proxy unexpectedly listening on %s", p.Addr())
	}
}

func TestProxyProbeIntervalWatchWithoutReporter(t *testing.T) {
	kv := configstore.NewMemoryKV()
	store := config.New(kv, "/cloudnet")
	p := New(Config{ConfigStore: store, ProbeInterval: 5 * time.Second, PathProbeInterval: 3 * time.Second})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go p.watchConfig(ctx)
	if err := kv.Put(ctx, "/cloudnet/config/probe_interval_second", "7"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "proxy probe interval", func() bool { return p.probeInt.Duration() == 7*time.Second })
	if err := kv.Put(ctx, "/cloudnet/config/path_probe_interval_second", "3"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "proxy path interval", func() bool { return p.pathInt.Duration() == 3*time.Second })
	if err := kv.Delete(ctx, "/cloudnet/config/probe_interval_second"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "proxy probe fallback", func() bool { return p.probeInt.Duration() == 5*time.Second })
	if got := p.pathInt.Duration(); got != 3*time.Second {
		t.Fatalf("path interval changed to %v", got)
	}
}

func TestProxyProbeIntervalDefaults(t *testing.T) {
	p := New(Config{})
	if got := p.ProbeInterval(); got != 30*time.Second {
		t.Fatalf("default ProbeInterval = %v, want 30s", got)
	}
	if got := p.pathInt.Duration(); got != 30*time.Second {
		t.Fatalf("default PathProbeInterval = %v, want 30s", got)
	}
}
