package appmgr

import (
	"context"
	"crypto/rand"
	"fmt"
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
	"github.com/danielrqzeng/cloudnet/internal/etcdrbac"
	"github.com/danielrqzeng/cloudnet/internal/etcdutil"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/mgr"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/registry"
	"github.com/danielrqzeng/cloudnet/internal/session"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

type fileConfig struct {
	// Listen 是 HTTP 管理 API 的监听地址。
	Listen string `yaml:"listen"`
	// AdminToken 用于认证管理 API 调用，不能为空。
	AdminToken string `yaml:"adminToken"`
	// Etcd 是逗号分隔的 etcd 端点列表。
	Etcd string `yaml:"etcd"`
	// IssueTokenFor 在启动时为该节点打印有效期为 1 小时的加入令牌。
	IssueTokenFor string `yaml:"issueTokenFor"`
	// Collector 在设置 etcd 时启动基于领导者选举的 matrix 采集器。
	Collector bool `yaml:"collector"`
	// StateDir 存储 CA 证书和私钥。
	StateDir string `yaml:"stateDir"`
	// EtcdCA、EtcdCert、EtcdKey、EtcdUser 和 EtcdPassword 用于认证到 etcd。
	EtcdCA       string `yaml:"etcdCA"`
	EtcdCert     string `yaml:"etcdCert"`
	EtcdKey      string `yaml:"etcdKey"`
	EtcdUser     string `yaml:"etcdUser"`
	EtcdPassword string `yaml:"etcdPassword"`
	// JoinSecret 是加入令牌使用的共享 HMAC 密钥。
	JoinSecret string `yaml:"joinSecret"`
	// TLSCert 和 TLSKey 启用 HTTPS 管理 API。
	TLSCert string `yaml:"tlsCert"`
	TLSKey  string `yaml:"tlsKey"`
	// SessionDB 是 SQLite 会话存储路径；为空时禁用。
	SessionDB string `yaml:"sessionDB"`
	// SessionKeyFile 是受信任会话密钥 JSON 的路径；为空时禁用。
	SessionKeyFile string `yaml:"sessionKeyFile"`
	// NTPServer 是 NTP 服务器。为空时在开发环境使用主机时钟。
	NTPServer string `yaml:"ntpServer"`
	// NTPIntervalSecond 是 NTP 重新同步间隔，单位为整数秒。
	NTPIntervalSecond int64 `yaml:"ntpIntervalSecond"`
}

// NewCommand 构建 cloudnet-mgr 命令。启动仅通过 YAML 配置。
func NewCommand() *cobra.Command {
	var (
		configFile  string
		listen      string
		adminToken  string
		etcd        string
		tokenNode   string
		collector   bool
		stateDir    string
		etcdCA      string
		etcdCert    string
		etcdKey     string
		joinSecret  string
		tlsCert     string
		tlsKey      string
		etcdUser    string
		etcdPass    string
		sessionDB   string
		keyFile     string
		ntpServer   string
		ntpInterval time.Duration
	)
	cmd := &cobra.Command{
		Use:   types.BinaryMgr,
		Short: "Run the management API and certificate issuer",
		RunE: func(cmd *cobra.Command, args []string) error {
			if configFile == "" {
				return fmt.Errorf("--config is required")
			}
			var fc fileConfig
			if err := configfile.LoadInto(configFile, &fc); err != nil {
				return err
			}
			listen, adminToken, etcd = fc.Listen, fc.AdminToken, fc.Etcd
			tokenNode, collector, stateDir = fc.IssueTokenFor, fc.Collector, fc.StateDir
			etcdCA, etcdCert, etcdKey = fc.EtcdCA, fc.EtcdCert, fc.EtcdKey
			joinSecret, tlsCert, tlsKey = fc.JoinSecret, fc.TLSCert, fc.TLSKey
			etcdUser, etcdPass, sessionDB, keyFile = fc.EtcdUser, fc.EtcdPassword, fc.SessionDB, fc.SessionKeyFile
			ntpServer = fc.NTPServer
			ntpInterval = secondsOr(fc.NTPIntervalSecond, types.DefaultNTPInterval)
			if adminToken == "" {
				return fmt.Errorf("adminToken is required in the config")
			}
			ca, err := pki.LoadOrCreateCA(stateDir)
			if err != nil {
				return err
			}
			var secret []byte
			if joinSecret != "" {
				secret = []byte(joinSecret)
			} else {
				secret = make([]byte, 32)
				if _, err := rand.Read(secret); err != nil {
					return err
				}
				log.Printf("warning: ephemeral join secret; set --join-secret for multi-replica mgr")
			}
			var endpoints []string
			if etcd != "" {
				endpoints = strings.Split(etcd, ",")
			}
			var store registry.Store = registry.NewMemory()
			var etcdCli *clientv3.Client
			if len(endpoints) > 0 {
				var err error
				etcdCli, err = etcdutil.NewWithAuth(endpoints, etcdCA, etcdCert, etcdKey, etcdUser, etcdPass)
				if err != nil {
					return err
				}
				defer etcdCli.Close()
				store = registry.NewEtcdClient(etcdCli, types.DefaultPrefix)
			}
			var tokens pki.JoinTokens
			if etcdCli != nil {
				tokens = pki.NewEtcdTokenStore(etcdCli, types.DefaultPrefix, secret)
			} else {
				tokens = pki.NewTokenStore(secret)
			}
			srv := mgr.NewServer(store, adminToken, ca, tokens, endpoints)
			if etcdCli != nil {
				srv.SetKeyKV(matrix.NewEtcdKV(etcdCli), types.DefaultPrefix)
			} else if keyFile != "" {
				if err := os.MkdirAll(filepath.Dir(keyFile), 0o700); err != nil {
					return err
				}
				if err := srv.SetKeyFile(keyFile); err != nil {
					return err
				}
			}
			if sessionDB != "" {
				if err := os.MkdirAll(filepath.Dir(sessionDB), 0o700); err != nil {
					return err
				}
				sessionStore, err := session.OpenSQLite(sessionDB)
				if err != nil {
					return err
				}
				defer sessionStore.Close()
				srv.SetSessionStore(sessionStore)
			}
			if etcdCli != nil {
				srv.SetRevocations(pki.NewKVRevocations(matrix.NewEtcdKV(etcdCli), types.DefaultPrefix))
			} else {
				srv.SetRevocations(pki.NewMemoryRevocations())
			}

			if tokenNode != "" {
				tok, err := tokens.Issue(tokenNode, nil, time.Hour)
				if err != nil {
					return err
				}
				log.Printf("join token for %s (1h): %s", tokenNode, tok)
			}

			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			if ntpServer != "" {
				ntp := clock.NewNTP(ntpServer, ntpInterval)
				if err := ntp.Run(ctx); err != nil {
					return fmt.Errorf("initial ntp sync: %w", err)
				}
			}

			if sessionDB != "" {
				go func() {
					ticker := time.NewTicker(time.Hour)
					defer ticker.Stop()
					for {
						select {
						case <-ctx.Done():
							return
						case <-ticker.C:
							_ = srv.CleanupSessions(ctx, 7*24*time.Hour)
						}
					}
				}()
			}

			if etcdCli != nil {
				srv.SetReady(func(ctx context.Context) error {
					_, err := etcdCli.Get(ctx, "/cloudnet/")
					return err
				})
				srv.SetConfig(config.New(matrix.NewEtcdKV(etcdCli), types.DefaultPrefix))
				srv.SetSessions(matrix.NewEtcdKV(etcdCli), types.DefaultPrefix)
				if etcdUser != "" {
					srv.SetNodeProvisioner(etcdProvisioner{cli: etcdCli, prefix: types.DefaultPrefix})
				}
				if collector {
					go matrix.NewEtcdCollector(etcdCli, types.DefaultPrefix, 10*time.Second, nil).Run(ctx)
					log.Printf("matrix collector started (leader-elected)")
				}
			}

			httpSrv := &http.Server{Addr: listen, Handler: srv.Handler()}
			go func() {
				<-ctx.Done()
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = httpSrv.Shutdown(shutdownCtx)
			}()
			log.Printf("mgr listening on %s", listen)
			var serveErr error
			if tlsCert != "" || tlsKey != "" {
				if tlsCert == "" || tlsKey == "" {
					return fmt.Errorf("both --tls-cert and --tls-key are required")
				}
				serveErr = httpSrv.ListenAndServeTLS(tlsCert, tlsKey)
			} else {
				serveErr = httpSrv.ListenAndServe()
			}
			if serveErr != nil && serveErr != http.ErrServerClosed {
				return serveErr
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&configFile, "config", "c", "", "YAML config file")
	cmd.AddCommand(newCtlCmd(), newPKICmd(), newEchoCmd(), newJoinCmd(), newRenewCmd(),
		newEtcdBootstrapCmd(), newSessionKeyCmd(), newVersionCmd())
	return cmd
}

type etcdProvisioner struct {
	cli    *clientv3.Client
	prefix string
}

// ProvisionNode 创建每个节点专用的 etcd 凭据。
func (p etcdProvisioner) ProvisionNode(ctx context.Context, nodeID string, index uint32) (string, string, error) {
	creds, err := etcdrbac.New(p.cli, p.prefix).ProvisionNode(ctx, nodeID, index)
	if err != nil {
		return "", "", err
	}
	return creds.User, creds.Password, nil
}

// secondsOr 将整数秒转换为时长，零或负值使用 fallback。
func secondsOr(seconds int64, fallback time.Duration) time.Duration {
	if seconds <= 0 {
		return fallback
	}
	return time.Duration(seconds) * time.Second
}
