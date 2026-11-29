package integration

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/danielrqzeng/cloudnet/internal/endpoint"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/node"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func certPair(t *testing.T, ca *pki.CA, id string) ([]byte, []byte) {
	t.Helper()
	key, csr, err := pki.NewCSR(id)
	if err != nil {
		t.Fatal(err)
	}
	certPEM, err := ca.Issue(csr, id, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return certPEM, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

func waitAddr(t *testing.T, fn func() string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if fn() != "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("address not ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitCond(t *testing.T, what string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if fn() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("timeout waiting for " + what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func putNode(t *testing.T, cli *clientv3.Client, prefix string, reg model.NodeRegistration) {
	t.Helper()
	b, err := json.Marshal(reg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cli.Put(context.Background(), prefix+"/nodes/"+reg.ID, string(b)); err != nil {
		t.Fatal(err)
	}
}

func startTCPEcho(t *testing.T) uint16 {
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

func TestFullOverlayWithEtcd(t *testing.T) {
	cli := startEtcd(t)
	prefix := fmt.Sprintf("/cloudnet-e2e-%d", time.Now().UnixNano())
	kv := matrix.NewEtcdKV(cli)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go matrix.NewEtcdCollector(cli, prefix, 50*time.Millisecond, nil).Run(ctx)

	ca, err := pki.NewCA("cloudnet-e2e")
	if err != nil {
		t.Fatal(err)
	}
	p1Cert, p1Key := certPair(t, ca, "proxy-1")
	p2Cert, p2Key := certPair(t, ca, "proxy-2")
	p1Server, _ := tunnel.ServerTLS(p1Cert, p1Key, ca.CertPEM)
	p1Client, _ := tunnel.ClientTLS(p1Cert, p1Key, ca.CertPEM)
	p2Server, _ := tunnel.ServerTLS(p2Cert, p2Key, ca.CertPEM)
	p2Client, _ := tunnel.ClientTLS(p2Cert, p2Key, ca.CertPEM)

	gA, gB := matrix.New(), matrix.New()
	lA, lB := matrix.New(), matrix.New()
	sockB := filepath.Join(t.TempDir(), "ep-b.sock")
	epB := endpoint.New(endpoint.Config{Socket: sockB})
	go func() { _ = epB.Run(ctx) }()
	waitCond(t, "endpoint B", func() bool { _, err := os.Stat(sockB); return err == nil })

	pB := proxy.New(proxy.Config{
		NodeID: 2, ListenAddr: "127.0.0.1:0", EndpointSocket: sockB,
		Matrix: gB, Local: lB, KV: kv, Prefix: prefix,
		ProbeInterval: 20 * time.Millisecond,
		ServerTLS:     p2Server, ClientTLS: p2Client,
	})
	go func() { _ = pB.Run(ctx) }()
	waitAddr(t, pB.Addr)
	go node.NewDiscovery(cli, prefix, 2, pB.AddPeer).Run(ctx)
	putNode(t, cli, prefix, model.NodeRegistration{
		ID: "proxy-2", Index: 2,
		Inner: model.Inner{Scheme: "quic", ExternalAddr: pB.Addr()},
	})

	pA := proxy.New(proxy.Config{
		NodeID: 1, ListenAddr: "127.0.0.1:0", IngressAddr: "127.0.0.1:0",
		EndpointSocket: filepath.Join(t.TempDir(), "unused.sock"),
		Matrix:         gA, Local: lA, KV: kv, Prefix: prefix,
		ProbeInterval: 20 * time.Millisecond,
		ServerTLS:     p1Server, ClientTLS: p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitAddr(t, pA.IngressAddr)
	go node.NewDiscovery(cli, prefix, 1, pA.AddPeer).Run(ctx)
	putNode(t, cli, prefix, model.NodeRegistration{
		ID: "proxy-1", Index: 1,
		Inner: model.Inner{Scheme: "quic", ExternalAddr: pA.Addr()},
	})

	waitCond(t, "discovered links", func() bool { return pA.PeerReadyFor(2) && pB.PeerReadyFor(1) })
	waitCond(t, "distributed matrix", func() bool { return gA.Has(1, 2) && gB.Has(1, 2) })

	backendPort := startTCPEcho(t)
	epA := endpoint.New(endpoint.Config{
		ListenAddr: "127.0.0.1:0", ForwardNode: 2, ForwardPort: backendPort,
		ProxyIngress: pA.IngressAddr(),
	})
	go func() { _ = epA.Run(ctx) }()
	waitAddr(t, epA.Addr)

	conn, err := net.Dial("tcp", epA.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "hello" {
		t.Fatalf("got %q", buf)
	}
}
