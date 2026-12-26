package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
	"github.com/danielrqzeng/cloudnet/internal/controlproto"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/pkg/embed"
)

func TestEmbedDiscoversProxyFromManager(t *testing.T) {
	ca, err := pki.NewCA("cloudnet-embed-discovery")
	if err != nil {
		t.Fatal(err)
	}
	proxyCert, proxyKey := certFor(t, ca, "proxy-300")
	serverTLS, _ := transport.ServerTLS(proxyCert, proxyKey, ca.CertPEM)
	clientTLS, _ := transport.ClientTLS(proxyCert, proxyKey, ca.CertPEM)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := proxy.New(proxy.Config{
		NodeID: 300, Listeners: proxyListeners("quic"), ListenConfigured: true,
		ServerTLS: serverTLS, ClientTLS: clientTLS,
	})
	go func() { _ = p.Run(ctx) }()
	waitFor(t, "dynamic proxy", func() bool { return p.Addr() != "" })

	mgr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request: %v", err)
			return
		}
		var req api.Request
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		var data any
		switch r.URL.Path {
		case "/cloudnet/node/api/v1/sync":
			data = controlproto.SyncResponse{SyncAfterSeconds: 3600}
		case "/cloudnet/node/api/v1/proxy-peers":
			data = controlproto.ProxyPeersResponse{Nodes: []model.NodeRegistration{{
				ID: "proxy-300", Index: 300, Type: "proxy",
				Inner: model.Inner{Scheme: "quic", InternalAddr: p.Addr()},
			}}}
		default:
			t.Errorf("unexpected control path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		raw, err := json.Marshal(data)
		if err != nil {
			t.Errorf("marshal response: %v", err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.Response{
			Code: 0, RequestID: req.RequestID, Time: time.Now().UnixMilli(), Data: raw,
		})
	}))
	defer mgr.Close()

	state := t.TempDir()
	target, err := embed.New(embed.Config{
		Name: "target", SelfNodeID: 201, TLSClient: clientTLS,
		ManagerURL: mgr.URL, ControlToken: "test-token", StateDB: state + "/target.db",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	ln, err := target.ListenNode()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	waitFor(t, "dynamic target link", func() bool { return p.PeerReadyFor(201) })

	source, err := embed.New(embed.Config{
		Name: "source", SelfNodeID: 200, TLSClient: clientTLS,
		ManagerURL: mgr.URL, ControlToken: "test-token", StateDB: state + "/source.db",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()

	callCtx, callCancel := context.WithTimeout(ctx, 10*time.Second)
	defer callCancel()
	conn, err := source.DialNode(callCtx, 201)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("dynamic")); err != nil {
		t.Fatal(err)
	}
	accepted := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, len("dynamic"))
		if _, err := io.ReadFull(c, buf); err == nil {
			accepted <- string(buf)
		}
	}()
	select {
	case got := <-accepted:
		if got != "dynamic" {
			t.Fatalf("node stream = %q", got)
		}
	case <-callCtx.Done():
		t.Fatal("target did not accept node stream")
	}
}
