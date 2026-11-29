package integration

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.etcd.io/etcd/client/pkg/v3/transport"
	"go.etcd.io/etcd/server/v3/embed"

	"github.com/danielrqzeng/cloudnet/internal/etcdutil"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/pki"
)

func writeCertFiles(t *testing.T, dir string, ca *pki.CA, server bool) (certFile, keyFile string) {
	t.Helper()
	key, csr, err := pki.NewCSR("etcd-server")
	if err != nil {
		t.Fatal(err)
	}
	var certPEM []byte
	if server {
		certPEM, err = ca.IssueWithSANs(csr, "etcd-server", time.Hour,
			[]string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")})
	} else {
		certPEM, err = ca.Issue(csr, "etcd-client", time.Hour)
	}
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	certFile = filepath.Join(dir, "cert.pem")
	keyFile = filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

func TestEtcdMTLS(t *testing.T) {
	ca, err := pki.NewCA("etcd-test")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	serverCert, serverKey := writeCertFiles(t, dir, ca, true)
	clientDir := filepath.Join(dir, "client")
	_ = os.MkdirAll(clientDir, 0o700)
	clientCert, clientKey := writeCertFiles(t, clientDir, ca, false)
	caFile := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caFile, ca.CertPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	clientPort, peerPort := freePort(t), freePort(t)
	cfg := embed.NewConfig()
	cfg.Name = "tls-test"
	cfg.Dir = filepath.Join(dir, "data")
	cfg.LogLevel = "error"
	cfg.ListenClientUrls = []url.URL{{Scheme: "https", Host: fmt.Sprintf("127.0.0.1:%d", clientPort)}}
	cfg.AdvertiseClientUrls = cfg.ListenClientUrls
	cfg.ListenPeerUrls = []url.URL{{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", peerPort)}}
	cfg.AdvertisePeerUrls = cfg.ListenPeerUrls
	cfg.InitialCluster = fmt.Sprintf("tls-test=http://127.0.0.1:%d", peerPort)
	cfg.ClusterState = embed.ClusterStateFlagNew
	cfg.ClientTLSInfo = transport.TLSInfo{
		CertFile: serverCert, KeyFile: serverKey,
		TrustedCAFile: caFile, ClientCertAuth: true,
	}

	e, err := embed.StartEtcd(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	select {
	case <-e.Server.ReadyNotify():
	case <-time.After(30 * time.Second):
		t.Fatal("etcd not ready")
	}

	endpoint := fmt.Sprintf("127.0.0.1:%d", clientPort)
	cli, err := etcdutil.New([]string{endpoint}, caFile, clientCert, clientKey)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := cli.Put(ctx, "/tls/key", "value"); err != nil {
		t.Fatal(err)
	}
	kv := matrix.NewEtcdKV(cli)
	got, ok, err := kv.Get(ctx, "/tls/key")
	if err != nil || !ok || got != "value" {
		t.Fatalf("get %q ok=%v err=%v", got, ok, err)
	}

	// A client without a certificate must be rejected by etcd.
	noCert, err := etcdutil.New([]string{endpoint}, caFile, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer noCert.Close()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	if _, err := noCert.Get(ctx2, "/tls/key"); err == nil {
		t.Fatal("etcd accepted a client without a certificate")
	}
}
