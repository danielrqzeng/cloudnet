package join

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// Config 控制加入流程。
type Config struct {
	// MgrURL 是管理 API 的基础 URL。
	MgrURL string
	// Token 是一次性加入 JWT。
	Token string
	// NodeID 是注册的节点名称。
	NodeID string
	// Index 是数字节点 id。
	Index uint32
	// Type 是节点类型：proxy、embed 或 mgr。
	Type string
	// Inner 是通告的传输地址。
	Inner model.Inner
	// StateDir 接收签发的证书和密钥。
	StateDir string
	// MgrCA 校验管理 API 证书。
	MgrCA string
	// HTTPClient 可选地覆盖默认 HTTP 客户端。
	HTTPClient *http.Client
}

type request struct {
	Token string                 `json:"token"`
	CSR   []byte                 `json:"csr"`
	Node  model.NodeRegistration `json:"node"`
}

type response struct {
	Cert                   []byte `json:"cert"`
	CA                     []byte `json:"ca"`
	NodeIndex              uint32 `json:"node_index,omitempty"`
	ControlURL             string `json:"control_url,omitempty"`
	APIKey                 string `json:"api_key,omitempty"`
	ControlIntervalSeconds int    `json:"control_interval_seconds,omitempty"`
}

// Run 执行一次性加入，并写入 ca.pem/node.pem/node-key.pem。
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

// Run 加入网络并写入签发的节点证书。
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
			Type:  cfg.Type,
			Inner: cfg.Inner,
		},
	}
	payload, err := api.EncodeRequest(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.MgrURL+"/cloudnet/node/api/v1/join", bytes.NewReader(payload))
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
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	var out response
	decodeErr := api.DecodeResponse(raw, &out)
	if resp.StatusCode != http.StatusOK {
		var apiErr *api.Error
		if errors.As(decodeErr, &apiErr) && apiErr.Msg != "" {
			return fmt.Errorf("join failed: %s: %s", resp.Status, apiErr.Msg)
		}
		return fmt.Errorf("join failed: %s: %s", resp.Status, clipDiagnostic(raw))
	}
	if decodeErr != nil {
		return fmt.Errorf("join response: %w", decodeErr)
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
	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "EC PRIVATE KEY",
		Bytes: keyDER,
	})
	if err := os.WriteFile(filepath.Join(cfg.StateDir, "ca.pem"), out.CA, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(cfg.StateDir, "node.pem"), out.Cert, 0o644); err != nil {
		return err
	}
	if out.APIKey != "" {
		if err := os.WriteFile(filepath.Join(cfg.StateDir, "control-token"), []byte(out.APIKey), 0o600); err != nil {
			return err
		}
	}
	if out.ControlURL != "" {
		if err := os.WriteFile(filepath.Join(cfg.StateDir, "control-url"), []byte(out.ControlURL), 0o600); err != nil {
			return err
		}
	}
	if out.ControlIntervalSeconds > 0 {
		if err := os.WriteFile(filepath.Join(cfg.StateDir, "control-interval"),
			[]byte(fmt.Sprintf("%d", out.ControlIntervalSeconds)), 0o600); err != nil {
			return err
		}
	}
	if out.NodeIndex != 0 {
		if err := os.WriteFile(filepath.Join(cfg.StateDir, "node-id"),
			[]byte(fmt.Sprintf("%d\n", out.NodeIndex)), 0o600); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(cfg.StateDir, "node-key.pem"), keyPEM, 0o600)
}

const maxDiagnosticBody = 4096

func clipDiagnostic(body []byte) string {
	text := strings.TrimSpace(string(body))
	if len(text) > maxDiagnosticBody {
		text = text[:maxDiagnosticBody] + "..."
	}
	return text
}
