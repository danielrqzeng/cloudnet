package join

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// Config controls the join flow.
type Config struct {
	// MgrURL is the management API base URL.
	MgrURL string
	// Token is the one-time join JWT.
	Token string
	// NodeID is the registered node name.
	NodeID string
	// Index is the numeric node id.
	Index uint32
	// Inner is the advertised transport address.
	Inner model.Inner
	// StateDir receives the issued certificate and key.
	StateDir string
	// MgrCA verifies the management API certificate.
	MgrCA string
	// HTTPClient optionally overrides the default HTTP client.
	HTTPClient *http.Client
}

type request struct {
	Token string                 `json:"token"`
	CSR   []byte                 `json:"csr"`
	Node  model.NodeRegistration `json:"node"`
}

type response struct {
	Cert          []byte   `json:"cert"`
	CA            []byte   `json:"ca"`
	EtcdEndpoints []string `json:"etcd_endpoints"`
	EtcdUser      string   `json:"etcd_user,omitempty"`
	EtcdPassword  string   `json:"etcd_password,omitempty"`
}

// Run performs the one-time join and writes ca.pem/node.pem/node-key.pem.
func mgrClient(caFile string) (*http.Client, error) {
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("invalid mgr CA")
		}
		tlsCfg.RootCAs = pool
	}
	return &http.Client{
		Timeout:   15 * time.Second,
		Transport: &http.Transport{TLSClientConfig: tlsCfg},
	}, nil
}

// Run joins the network and writes the issued node certificate.
func Run(ctx context.Context, cfg Config) error {
	if cfg.Inner.Scheme == "" {
		cfg.Inner.Scheme = types.TransportQUIC
	}
	key, csr, err := pki.NewCSR(cfg.NodeID)
	if err != nil {
		return err
	}
	body := request{
		Token: cfg.Token,
		CSR:   csr,
		Node: model.NodeRegistration{
			ID:    cfg.NodeID,
			Index: cfg.Index,
			Inner: cfg.Inner,
		},
	}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.MgrURL+"/api/v1/join", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := cfg.HTTPClient
	if client == nil {
		client, err = mgrClient(cfg.MgrCA)
		if err != nil {
			return err
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("join failed: %s: %s", resp.Status, msg)
	}
	var out response
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return err
	}
	if len(out.Cert) == 0 || len(out.CA) == 0 {
		return fmt.Errorf("join response is missing cert/ca")
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(filepath.Join(cfg.StateDir, "ca.pem"), out.CA, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(cfg.StateDir, "node.pem"), out.Cert, 0o644); err != nil {
		return err
	}
	if out.EtcdUser != "" {
		if err := os.WriteFile(filepath.Join(cfg.StateDir, "etcd-user"), []byte(out.EtcdUser), 0o600); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(cfg.StateDir, "etcd-pass"), []byte(out.EtcdPassword), 0o600); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(cfg.StateDir, "node-key.pem"), keyPEM, 0o600)
}
