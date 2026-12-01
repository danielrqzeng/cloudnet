package renew

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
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

	"github.com/danielrqzeng/cloudnet/internal/pki"
)

// Config controls certificate renewal.
type Config struct {
	// MgrURL is the management API base URL.
	MgrURL string
	// MgrCA is the CA used to verify the management API.
	MgrCA string
	// StateDir contains node.pem and node-key.pem.
	StateDir string
	// RenewBefore is the renewal window before expiry.
	RenewBefore time.Duration
	// Interval is the retry/check interval.
	Interval time.Duration
	// Force renews even when not inside the renewal window.
	Force bool
}

type request struct {
	Cert      []byte `json:"cert"`
	CSR       []byte `json:"csr"`
	Nonce     []byte `json:"nonce"`
	Signature []byte `json:"signature"`
}

type response struct {
	Cert []byte `json:"cert"`
	CA   []byte `json:"ca"`
}

// Once renews the certificate if it is inside the renewal window (or Force).
func Once(ctx context.Context, cfg Config) (bool, error) {
	if cfg.RenewBefore <= 0 {
		cfg.RenewBefore = 24 * time.Hour
	}
	certPath := filepath.Join(cfg.StateDir, "node.pem")
	keyPath := filepath.Join(cfg.StateDir, "node-key.pem")
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return false, err
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return false, err
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return false, err
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return false, err
	}
	if !cfg.Force && time.Until(leaf.NotAfter) > cfg.RenewBefore {
		return false, nil
	}
	nodeID, err := pki.NodeIDFromCert(leaf)
	if err != nil {
		return false, err
	}

	key, csr, err := pki.NewCSR(nodeID)
	if err != nil {
		return false, err
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return false, err
	}
	oldKey, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if !ok {
		return false, fmt.Errorf("node key is not ECDSA")
	}
	sig, err := pki.Sign(oldKey, append(append([]byte{}, csr...), nonce...))
	if err != nil {
		return false, err
	}
	body, _ := json.Marshal(request{Cert: certPEM, CSR: csr, Nonce: nonce, Signature: sig})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.MgrURL+"/api/v1/renew", bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 15 * time.Second}
	if cfg.MgrCA != "" {
		caPEM, err := os.ReadFile(cfg.MgrCA)
		if err != nil {
			return false, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return false, fmt.Errorf("invalid mgr CA")
		}
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12, RootCAs: pool,
		}}
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return false, fmt.Errorf("renew failed: %s: %s", resp.Status, msg)
	}
	var out response
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return false, err
	}
	if len(out.Cert) == 0 {
		return false, fmt.Errorf("renew response is missing cert")
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return false, err
	}
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := writeAtomic(certPath, out.Cert, 0o644); err != nil {
		return false, err
	}
	if err := writeAtomic(keyPath, keyPEM, 0o600); err != nil {
		return false, err
	}
	if len(out.CA) > 0 {
		if err := writeAtomic(filepath.Join(cfg.StateDir, "ca.pem"), out.CA, 0o644); err != nil {
			return false, err
		}
	}
	return true, nil
}

// Run periodically renews the node certificate until ctx is canceled.
func Run(ctx context.Context, cfg Config) {
	if cfg.Interval <= 0 {
		cfg.Interval = time.Hour
	}
	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	for {
		_, _ = Once(ctx, cfg)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
