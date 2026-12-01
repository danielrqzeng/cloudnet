package appendpoint

import (
	"context"
	"encoding/base64"
	"fmt"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/danielrqzeng/cloudnet/internal/clock"
	"github.com/danielrqzeng/cloudnet/internal/configfile"
	"github.com/danielrqzeng/cloudnet/internal/endpoint"
	"github.com/danielrqzeng/cloudnet/internal/httpgw"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

type fileConfig struct {
	// Listen 是本地 TCP 入口地址。为空时禁用 TCP 访问。
	Listen string `yaml:"listen"`
	// UDPListen 是可选的本地 UDP 入口地址。
	UDPListen string `yaml:"udpListen"`
	// ForwardNode 是被接受连接的目标节点 ID。
	ForwardNode uint32 `yaml:"forwardNode"`
	// ForwardPort 是目标服务端口。
	ForwardPort uint16 `yaml:"forwardPort"`
	// ProxyIngress 是主要的本地代理入口地址。
	ProxyIngress string `yaml:"proxyIngress"`
	// ProxyIngresses 是额外的一跳候选地址。
	ProxyIngresses []string `yaml:"proxyIngresses"`
	// Socket 是用于 overlay 投递的可选本地 UDS。
	Socket string `yaml:"socket"`

	// HTTPListen 是可选的 HTTP L7 入口地址。
	HTTPListen string `yaml:"httpListen"`
	// HTTPRoutes 是 host/path=node:port 形式的 L7 路由。
	HTTPRoutes []string `yaml:"httpRoute"`
	// HTTPTLSCert 是 HTTP 入口的证书路径。
	HTTPTLSCert string `yaml:"httpTLSCert"`
	// HTTPTLSKey 是 HTTP 入口的私钥路径。
	HTTPTLSKey string `yaml:"httpTLSKey"`
	// HTTPMaxBody 是最大请求体字节数；零表示不限制。
	HTTPMaxBody int64 `yaml:"httpMaxBody"`
	// HTTPTimeoutSecond 是上游超时时间，单位为整数秒。
	HTTPTimeoutSecond int64 `yaml:"httpTimeoutSecond"`
	// HTTPRPS 是每秒请求数上限；零表示不启用限流。
	HTTPRPS float64 `yaml:"httpRPS"`
	// HTTPBurst 是限流的突发大小。
	HTTPBurst int `yaml:"httpBurst"`

	// SessionKey 是 base64 编码的端到端 PSK（16/24/32 字节）。
	SessionKey string `yaml:"sessionKey"`
	// SessionPrivateKey 是 base64 编码的 X25519 私钥（32 字节）。
	SessionPrivateKey string `yaml:"sessionPrivateKey"`
	// SessionSigningKey 是 base64 编码的 Ed25519 签名密钥（32 或 64 字节）。
	SessionSigningKey string `yaml:"sessionSigningKey"`
	// EmbedPublicKeys 是受信任的 embed Ed25519 公钥（base64，32 字节）。
	EmbedPublicKeys []string `yaml:"embedPublicKey"`
	// KeyBundleURL 是用于获取受信任 embed 公钥的 mgr URL。
	KeyBundleURL string `yaml:"keyBundleURL"`
	// KeyWatchURL 是用于实时密钥吊销的 mgr SSE URL。
	KeyWatchURL string `yaml:"keyWatchURL"`

	// NTPServer 是 NTP 服务器。为空时在开发环境使用主机时钟。
	NTPServer string `yaml:"ntpServer"`
	// NTPIntervalSecond 是 NTP 重新同步间隔，单位为整数秒。
	NTPIntervalSecond int64 `yaml:"ntpIntervalSecond"`
}

// NewCommand 构建 cloudnet-endpoint 命令。启动仅通过 YAML 配置。
func NewCommand() *cobra.Command {
	var configFile string
	cmd := &cobra.Command{
		Use:   types.BinaryEndpoint,
		Short: "Run a local endpoint agent",
		RunE: func(cmd *cobra.Command, args []string) error {
			if configFile == "" {
				return fmt.Errorf("--config is required")
			}
			var fc fileConfig
			if err := configfile.LoadInto(configFile, &fc); err != nil {
				return err
			}
			key, err := decodeOptional(fc.SessionKey, 16, 24, 32)
			if err != nil {
				return fmt.Errorf("sessionKey: %w", err)
			}
			priv, err := decodeOptional(fc.SessionPrivateKey, 32)
			if err != nil {
				return fmt.Errorf("sessionPrivateKey: %w", err)
			}
			sign, err := decodeOptional(fc.SessionSigningKey, 32, 64)
			if err != nil {
				return fmt.Errorf("sessionSigningKey: %w", err)
			}
			var embedPubs [][]byte
			for _, raw := range fc.EmbedPublicKeys {
				k, err := decodeOptional(raw, 32)
				if err != nil {
					return fmt.Errorf("embedPublicKey: %w", err)
				}
				embedPubs = append(embedPubs, k)
			}
			httpTimeout := secondsOr(fc.HTTPTimeoutSecond, types.DefaultHTTPTimeout)
			ntpInterval := secondsOr(fc.NTPIntervalSecond, types.DefaultNTPInterval)

			e := endpoint.New(endpoint.Config{
				ListenAddr: fc.Listen, UDPListenAddr: fc.UDPListen,
				ForwardNode: fc.ForwardNode, ForwardPort: fc.ForwardPort,
				ProxyIngress: fc.ProxyIngress, ProxyIngresses: fc.ProxyIngresses,
				Socket: fc.Socket, SessionKey: key, SessionPrivateKey: priv,
				SessionSigningKey: sign, EmbedPublicKeys: embedPubs,
				KeyBundleURL: fc.KeyBundleURL, KeyWatchURL: fc.KeyWatchURL,
			})
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			var clk clock.Clock = clock.System{}
			if fc.NTPServer != "" {
				ntp := clock.NewNTP(fc.NTPServer, ntpInterval)
				if err := ntp.Run(ctx); err != nil {
					return fmt.Errorf("initial ntp sync: %w", err)
				}
				clk = ntp
			}
			e.SetClock(clk)

			if fc.HTTPListen != "" {
				routes := make([]httpgw.Route, 0, len(fc.HTTPRoutes))
				for _, raw := range fc.HTTPRoutes {
					r, err := httpgw.ParseRoute(raw)
					if err != nil {
						return err
					}
					routes = append(routes, r)
				}
				gw := httpgw.New(httpgw.Config{
					ListenAddr: fc.HTTPListen, ProxyIngress: fc.ProxyIngress, Routes: routes,
					TLSCertFile: fc.HTTPTLSCert, TLSKeyFile: fc.HTTPTLSKey,
					MaxBodyBytes: fc.HTTPMaxBody, UpstreamTimeout: httpTimeout,
					RequestsPerSec: fc.HTTPRPS, Burst: fc.HTTPBurst,
				})
				go func() { _ = gw.Run(ctx) }()
			}
			return e.Run(ctx)
		},
	}
	cmd.Flags().StringVarP(&configFile, "config", "c", "", "YAML config file")
	return cmd
}

// decodeOptional 解码可选的 base64 值并检查其允许的长度。
func decodeOptional(raw string, sizes ...int) ([]byte, error) {
	if raw == "" {
		return nil, nil
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, err
	}
	for _, size := range sizes {
		if len(b) == size {
			return b, nil
		}
	}
	return nil, fmt.Errorf("decoded length %d is not one of %v", len(b), sizes)
}

// secondsOr 将整数秒转换为时长，零或负值使用 fallback。
func secondsOr(seconds int64, fallback time.Duration) time.Duration {
	if seconds <= 0 {
		return fallback
	}
	return time.Duration(seconds) * time.Second
}
