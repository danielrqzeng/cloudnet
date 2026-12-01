package appproxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/danielrqzeng/cloudnet/internal/clock"
	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/configfile"
	"github.com/danielrqzeng/cloudnet/internal/etcdutil"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/node"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/renew"
	"github.com/danielrqzeng/cloudnet/internal/session"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// fetchCRL 下载 CRL，并限制响应体大小。
func fetchCRL(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("crl status %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

// mgrHTTPClient 构建信任所配置 mgr CA 的 HTTP 客户端。
func mgrHTTPClient(caFile string) (*http.Client, error) {
	tr := &http.Transport{}
	if caFile != "" {
		pemBytes, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("invalid mgr CA")
		}
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	}
	return &http.Client{Transport: tr, Timeout: 10 * time.Second}, nil
}

type fileConfig struct {
	// NodeID 是用于 etcd 和帧路由的数值代理 ID。
	NodeID uint32 `yaml:"nodeID"`
	// Listen 是 QUIC/TCP 监听地址。
	Listen string `yaml:"listen"`
	// Peer 是简单双节点模式下单个静态对等节点地址。
	Peer string `yaml:"peer"`
	// Ingress 是本地 endpoint 入口地址。
	Ingress string `yaml:"ingress"`
	// EndpointSocket 是用于 overlay 投递的本地 endpoint UDS。
	EndpointSocket string `yaml:"endpointSocket"`
	// Cert、Key 和 CA 是节点证书材料的路径。
	Cert string `yaml:"cert"`
	Key  string `yaml:"key"`
	CA   string `yaml:"ca"`
	// Etcd 是逗号分隔的 etcd 端点列表。
	Etcd string `yaml:"etcd"`
	// NodeName 是写入 etcd 的人类可读节点 ID。
	NodeName string `yaml:"nodeName"`
	// Internal 是向对等节点通告的私有/VPC 地址。
	Internal string `yaml:"internal"`
	// WSListen 是可选的 WebSocket 监听地址。
	WSListen string `yaml:"wsListen"`
	// WSExternal 和 WSInternal 是向对等节点通告的 WebSocket 地址。
	WSExternal string `yaml:"wsExternal"`
	WSInternal string `yaml:"wsInternal"`
	// Label 是写入 etcd 的额外节点标签。
	Label []string `yaml:"label"`
	// Transit 将此代理标记为跨区域的中转锚点。
	Transit bool `yaml:"transit"`
	// Transport 选择 quic、tcp、both、ws 或 all。
	Transport string `yaml:"transport"`
	// PreferTransport 在 Transport 为 both 时选择首选传输方式。
	PreferTransport string `yaml:"preferTransport"`
	// Passive 禁用监听，仅主动拨号已配置的对等节点。
	Passive bool `yaml:"passive"`
	// EtcdCA、EtcdCert、EtcdKey、EtcdUser 和 EtcdPassword 用于认证到 etcd。
	EtcdCA       string `yaml:"etcdCA"`
	EtcdCert     string `yaml:"etcdCert"`
	EtcdKey      string `yaml:"etcdKey"`
	EtcdUser     string `yaml:"etcdUser"`
	EtcdPassword string `yaml:"etcdPassword"`
	// CRL 是用于验证对等节点证书的本地 CRL PEM。
	CRL string `yaml:"crl"`
	// Mgr 是用于证书续期的 mgr 基础 URL。
	Mgr string `yaml:"mgr"`
	// AutoRenew 在启用后于每次握手时重新加载证书。
	AutoRenew bool `yaml:"autoRenew"`
	// CRLURL 是定期获取的 mgr CRL URL。
	CRLURL string `yaml:"crlURL"`
	// MgrCA 是用于验证 mgr HTTPS 端点的 CA。
	MgrCA string `yaml:"mgrCA"`
	// CRLRefreshSecond 是 CRL 刷新间隔，单位为整数秒。
	CRLRefreshSecond int64 `yaml:"crlRefreshSecond"`
	// NTPServer 是 NTP 服务器。为空时在开发环境使用主机时钟。
	NTPServer string `yaml:"ntpServer"`
	// NTPIntervalSecond 是 NTP 重新同步间隔，单位为整数秒。
	NTPIntervalSecond int64 `yaml:"ntpIntervalSecond"`
	// RouteTTLSecond 是路由缓存的 TTL，单位为整数秒。
	RouteTTLSecond int64 `yaml:"routeTTLSecond"`
}

// NewCommand 构建 cloudnet-proxy 命令。启动仅通过 YAML 配置。
func NewCommand() *cobra.Command {
	var (
		configFile      string
		nodeID          uint32
		listen          string
		peer            string
		ingress         string
		endpointSocket  string
		certFile        string
		keyFile         string
		caFile          string
		etcdEndpoints   string
		nodeName        string
		transport       string
		preferTransport string
		passive         bool
		etcdCA          string
		etcdCert        string
		etcdKey         string
		crlFile         string
		internalAddr    string
		wsListen        string
		wsExternal      string
		wsInternal      string
		transit         bool
		labelFlags      []string
		mgrURL          string
		autoRenew       bool
		crlURL          string
		crlRefresh      time.Duration
		mgrCA           string
		etcdUser        string
		etcdPass        string
		ntpServer       string
		ntpInterval     time.Duration
		routeTTL        time.Duration
	)
	cmd := &cobra.Command{
		Use:   types.BinaryProxy,
		Short: "Run a data-plane proxy",
		RunE: func(cmd *cobra.Command, args []string) error {
			if configFile == "" {
				return fmt.Errorf("--config is required")
			}
			var fc fileConfig
			if err := configfile.LoadInto(configFile, &fc); err != nil {
				return err
			}
			nodeID, listen, peer, ingress = fc.NodeID, fc.Listen, fc.Peer, fc.Ingress
			endpointSocket, certFile, keyFile, caFile = fc.EndpointSocket, fc.Cert, fc.Key, fc.CA
			etcdEndpoints, nodeName, internalAddr = fc.Etcd, fc.NodeName, fc.Internal
			wsListen, wsExternal, wsInternal = fc.WSListen, fc.WSExternal, fc.WSInternal
			labelFlags, transit, transport, preferTransport, passive = fc.Label, fc.Transit, fc.Transport, fc.PreferTransport, fc.Passive
			etcdCA, etcdCert, etcdKey, etcdUser, etcdPass = fc.EtcdCA, fc.EtcdCert, fc.EtcdKey, fc.EtcdUser, fc.EtcdPassword
			crlFile, mgrURL, autoRenew, crlURL, mgrCA = fc.CRL, fc.Mgr, fc.AutoRenew, fc.CRLURL, fc.MgrCA
			ntpServer = fc.NTPServer
			if transport == "" {
				transport = types.TransportQUIC
			}
			crlRefresh = secondsOr(fc.CRLRefreshSecond, types.DefaultCRLRefresh)
			ntpInterval = secondsOr(fc.NTPIntervalSecond, types.DefaultNTPInterval)
			routeTTL = secondsOr(fc.RouteTTLSecond, types.DefaultRouteTTL)
			certPEM, err := os.ReadFile(certFile)
			if err != nil {
				return err
			}
			keyPEM, err := os.ReadFile(keyFile)
			if err != nil {
				return err
			}
			caPEM, err := os.ReadFile(caFile)
			if err != nil {
				return err
			}
			serverTLS, err := tunnel.ServerTLS(certPEM, keyPEM, caPEM)
			if err != nil {
				return err
			}
			clientTLS, err := tunnel.ClientTLS(certPEM, keyPEM, caPEM)
			if err != nil {
				return err
			}
			if autoRenew {
				serverTLS, err = tunnel.ServerTLSFromFiles(certFile, keyFile, caFile)
				if err != nil {
					return err
				}
				clientTLS, err = tunnel.ClientTLSFromFiles(certFile, keyFile, caFile)
				if err != nil {
					return err
				}
			}
			if crlFile != "" {
				crlPEM, err := os.ReadFile(crlFile)
				if err != nil {
					return err
				}
				verify, err := pki.CRLVerifier(crlPEM)
				if err != nil {
					return err
				}
				serverTLS.VerifyPeerCertificate = verify
				clientTLS.VerifyPeerCertificate = verify
			}
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			if crlURL != "" {
				set := pki.NewCRLSet()
				pemBytes, err := fetchCRL(ctx, crlURL)
				if err != nil {
					return fmt.Errorf("initial crl fetch: %w", err)
				}
				if err := set.Update(pemBytes); err != nil {
					return err
				}
				serverTLS.VerifyPeerCertificate = set.Verifier()
				clientTLS.VerifyPeerCertificate = set.Verifier()
				go func() {
					every := crlRefresh
					if every <= 0 {
						every = time.Hour
					}
					ticker := time.NewTicker(every)
					defer ticker.Stop()
					for {
						select {
						case <-ctx.Done():
							return
						case <-ticker.C:
							if pemBytes, err := fetchCRL(ctx, crlURL); err == nil {
								_ = set.Update(pemBytes)
							}
						}
					}
				}()
			}
			scheme := types.TransportQUIC
			if transport == types.TransportTCP {
				scheme = types.TransportTCP
			} else if transport == types.TransportWS {
				scheme = types.TransportWS
			}
			labels := map[string]string{"role": types.RoleProxy, "transports": transport}
			if transit {
				labels["transit"] = "true"
			}
			switch transport {
			case types.TransportBoth:
				labels["transports"] = types.TransportQUIC + "," + types.TransportTCP
			case types.TransportAll:
				labels["transports"] = types.TransportQUIC + "," + types.TransportTCP + "," + types.TransportWS
			}
			if wsListen != "" && !strings.Contains(labels["transports"], types.TransportWS) {
				labels["transports"] += "," + types.TransportWS
			}
			if wsExternal == "" {
				wsExternal = wsListen
			}
			for _, raw := range labelFlags {
				k, v, ok := strings.Cut(raw, "=")
				if !ok || k == "" {
					return fmt.Errorf("invalid --label %q", raw)
				}
				labels[k] = v
			}
			cfg := proxy.Config{
				NodeID: nodeID, ListenAddr: listen, PeerAddr: peer,
				IngressAddr: ingress, EndpointSocket: endpointSocket,
				ServerTLS: serverTLS, ClientTLS: clientTLS,
				Transport: transport, PreferTransport: preferTransport, Passive: passive,
				WSListenAddr: wsListen, RouteTTL: routeTTL,
			}
			if mgrURL != "" {
				client, err := mgrHTTPClient(mgrCA)
				if err != nil {
					return err
				}
				sink := session.NewHTTPSink(mgrURL+"/api/v1/session-batches", client)
				defer sink.Close()
				cfg.SessionSink = sink
			}

			var etcdCli *clientv3.Client
			if etcdEndpoints != "" {
				cli, err := etcdutil.NewWithAuth(strings.Split(etcdEndpoints, ","), etcdCA, etcdCert, etcdKey, etcdUser, etcdPass)
				if err != nil {
					log.Printf("etcd: %v (data plane continues)", err)
				} else {
					defer cli.Close()
					reg := model.NodeRegistration{
						ID:     nodeName,
						Index:  nodeID,
						Labels: labels,
						Inner: model.Inner{
							Scheme: scheme, ExternalAddr: listen, InternalAddr: internalAddr,
							WSExternalAddr: wsExternal, WSInternalAddr: wsInternal,
						},
					}
					go func() {
						if err := node.NewAgent(cli, types.DefaultPrefix, reg, 30*time.Second).Run(ctx); err != nil && ctx.Err() == nil {
							log.Printf("etcd register: %v", err)
						}
					}()
					cfg.KV = matrix.NewEtcdKV(cli)
					cfg.Matrix = matrix.New()
					cfg.Local = matrix.New()
					cfg.Prefix = types.DefaultPrefix
					cs := config.New(cfg.KV, types.DefaultPrefix)
					cfg.ProbeInterval = cs.Seconds(ctx, types.ConfigProbeIntervalSecond, cfg.ProbeInterval)
					cfg.PathProbeInterval = cs.Seconds(ctx, types.ConfigPathProbeIntervalSecond, cfg.PathProbeInterval)
					cfg.ConfigStore = cs
					etcdCli = cli
				}
			}

			var clk clock.Clock = clock.System{}
			if ntpServer != "" {
				ntp := clock.NewNTP(ntpServer, ntpInterval)
				if err := ntp.Run(ctx); err != nil {
					return fmt.Errorf("initial ntp sync: %w", err)
				}
				clk = ntp
			}
			cfg.Clock = clk
			p := proxy.New(cfg)
			p.SetContext(ctx)
			if etcdCli != nil {
				go node.NewDiscoveryCandidatesWithRemove(etcdCli, types.DefaultPrefix, nodeID, labels, p.AddPeerCandidates, p.RemovePeer).Run(ctx)
			}
			if autoRenew && mgrURL != "" {
				go renew.Run(ctx, renew.Config{
					MgrURL: mgrURL, MgrCA: mgrCA, StateDir: filepath.Dir(certFile),
					RenewBefore: 24 * time.Hour, Interval: time.Hour,
				})
			}
			return p.Run(ctx)
		},
	}
	cmd.Flags().StringVarP(&configFile, "config", "c", "", "YAML config file")
	return cmd
}

// secondsOr 将整数秒转换为时长，零或负值使用 fallback。
func secondsOr(seconds int64, fallback time.Duration) time.Duration {
	if seconds <= 0 {
		return fallback
	}
	return time.Duration(seconds) * time.Second
}
