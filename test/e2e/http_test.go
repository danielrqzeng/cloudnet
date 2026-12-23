package e2e

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/httpgw"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/transport"
)

func TestHTTPL7Routing(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-http")
	if err != nil {
		t.Fatal(err)
	}
	p1Cert, p1Key := certFor(t, ca, "proxy-1")
	p2Cert, p2Key := certFor(t, ca, "proxy-2")
	p1Server, _ := transport.ServerTLS(p1Cert, p1Key, ca.CertPEM)
	p1Client, _ := transport.ClientTLS(p1Cert, p1Key, ca.CertPEM)
	p2Server, _ := transport.ServerTLS(p2Cert, p2Key, ca.CertPEM)
	p2Client, _ := transport.ClientTLS(p2Cert, p2Key, ca.CertPEM)

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "app.test" {
			t.Errorf("backend host = %q", r.Host)
		}
		_, _ = io.WriteString(w, "hello http")
	}))
	defer backend.Close()
	_, portStr, _ := net.SplitHostPort(backend.Listener.Addr().String())
	portNum, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	backendPort := uint16(portNum)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pB := proxy.New(proxy.Config{
		NodeID:           2,
		Listeners:        proxyListeners("quic"),
		ListenConfigured: true,
		ServerTLS:        p2Server,
		ClientTLS:        p2Client,
	})
	go func() { _ = pB.Run(ctx) }()
	waitFor(t, "proxy B", func() bool { return pB.Addr() != "" })
	startEndpointLeaf(t, ctx, pB, 2, 100, p2Client)

	pA := proxy.New(proxy.Config{
		NodeID:           1,
		Listeners:        proxyListeners("quic", "tcp"),
		ListenConfigured: true,
		Peers:            map[uint32]string{2: pB.Addr()},
		ServerTLS:        p1Server,
		ClientTLS:        p1Client,
	})
	go func() { _ = pA.Run(ctx) }()
	waitFor(t, "proxy A ingress", func() bool { return pA.TCPAddr() != "" && pA.PeerReady() })

	gw := httpgw.New(httpgw.Config{
		ListenAddr:   "127.0.0.1:0",
		ProxyIngress: pA.TCPAddr(),
		TLSClient:    p1Client,
		Routes: []httpgw.Route{{
			Host:       "app.test",
			PathPrefix: "/",
			Node:       100,
			Port:       backendPort,
		}},
	})
	go func() { _ = gw.Run(ctx) }()
	waitFor(t, "gateway", func() bool { return gw.Addr() != "" })

	req, err := http.NewRequest(http.MethodGet, "http://"+gw.Addr()+"/anything", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "app.test"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "hello http" {
		t.Fatalf("body %q status %d", body, resp.StatusCode)
	}
}
