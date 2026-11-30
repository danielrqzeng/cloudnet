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
			if err := configfile.Apply(cmd, configFile); err != nil {
				return err
			}
			if adminToken == "" {
				return fmt.Errorf("admin-token is required (use --admin-token or set it in the config)")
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
	cmd.Flags().StringVar(&listen, "listen", types.DefaultMgrListen, "HTTP listen address")
	cmd.Flags().StringVar(&adminToken, "admin-token", types.DefaultAdminToken, "admin bearer token")
	cmd.Flags().StringVar(&etcd, "etcd", "", "comma-separated etcd endpoints advertised to nodes")
	cmd.Flags().StringVar(&tokenNode, "issue-token-for", types.DefaultIssuedNode, "print a one-hour join token for this node at startup")
	cmd.Flags().BoolVar(&collector, "collector", true, "run the leader-elected matrix collector when --etcd is set")
	cmd.Flags().StringVar(&stateDir, "state-dir", types.DefaultStateDir, "directory for the persisted CA")
	cmd.Flags().StringVar(&etcdCA, "etcd-ca", "", "etcd CA certificate PEM")
	cmd.Flags().StringVar(&etcdCert, "etcd-cert", "", "etcd client certificate PEM")
	cmd.Flags().StringVar(&etcdKey, "etcd-key", "", "etcd client key PEM")
	cmd.Flags().StringVar(&joinSecret, "join-secret", os.Getenv("CLOUDNET_JOIN_SECRET"), "shared HMAC secret for join tokens")
	cmd.Flags().StringVar(&tlsCert, "tls-cert", "", "mgr HTTPS certificate")
	cmd.Flags().StringVar(&tlsKey, "tls-key", "", "mgr HTTPS key")
	cmd.Flags().StringVar(&etcdUser, "etcd-user", "", "etcd admin username (for RBAC provisioning)")
	cmd.Flags().StringVar(&etcdPass, "etcd-password", "", "etcd admin password")
	cmd.Flags().StringVar(&sessionDB, "session-db", types.DefaultSessionDB, "SQLite session store (empty disables)")
	cmd.Flags().StringVar(&keyFile, "session-key-file", types.DefaultSessionKeyFile, "trusted session key JSON path (empty disables)")
	cmd.Flags().StringVar(&ntpServer, "ntp-server", "", "NTP server (required in production)")
	cmd.Flags().DurationVar(&ntpInterval, "ntp-interval", types.DefaultNTPInterval, "NTP resync interval")
	cmd.AddCommand(newCtlCmd(), newPKICmd(), newEchoCmd(), newJoinCmd(), newRenewCmd(),
		newEtcdBootstrapCmd(), newSessionKeyCmd(), newVersionCmd())
	configfile.HideFlagsExcept(cmd, "config")
	return cmd
}

type etcdProvisioner struct {
	cli    *clientv3.Client
	prefix string
}

func (p etcdProvisioner) ProvisionNode(ctx context.Context, nodeID string, index uint32) (string, string, error) {
	creds, err := etcdrbac.New(p.cli, p.prefix).ProvisionNode(ctx, nodeID, index)
	if err != nil {
		return "", "", err
	}
	return creds.User, creds.Password, nil
}
