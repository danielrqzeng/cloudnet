package main

import (
	"context"
	"crypto/rand"
	"log"
	"net/http"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/yourorg/cloudnet/internal/config"
	"github.com/yourorg/cloudnet/internal/etcdutil"
	"github.com/yourorg/cloudnet/internal/matrix"
	"github.com/yourorg/cloudnet/internal/mgr"
	"github.com/yourorg/cloudnet/internal/pki"
	"github.com/yourorg/cloudnet/internal/registry"
)

func newMgrCmd() *cobra.Command {
	var (
		listen     string
		adminToken string
		etcd       string
		tokenNode  string
		collector  bool
		stateDir   string
		etcdCA     string
		etcdCert   string
		etcdKey    string
	)
	cmd := &cobra.Command{
		Use:   "mgr",
		Short: "Run the management API and certificate issuer",
		RunE: func(cmd *cobra.Command, args []string) error {
			ca, err := pki.LoadOrCreateCA(stateDir)
			if err != nil {
				return err
			}
			secret := make([]byte, 32)
			if _, err := rand.Read(secret); err != nil {
				return err
			}
			tokens := pki.NewTokenStore(secret)
			var endpoints []string
			if etcd != "" {
				endpoints = strings.Split(etcd, ",")
			}
			var store registry.Store = registry.NewMemory()
			var etcdCli *clientv3.Client
			if len(endpoints) > 0 {
				var err error
				etcdCli, err = etcdutil.New(endpoints, etcdCA, etcdCert, etcdKey)
				if err != nil {
					return err
				}
				defer etcdCli.Close()
				store = registry.NewEtcdClient(etcdCli, "/cloudnet")
			}
			srv := mgr.NewServer(store, adminToken, ca, tokens, endpoints)

			if tokenNode != "" {
				tok, err := tokens.Issue(tokenNode, nil, time.Hour)
				if err != nil {
					return err
				}
				log.Printf("join token for %s (1h): %s", tokenNode, tok)
			}

			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			if etcdCli != nil {
				srv.SetConfig(config.New(matrix.NewEtcdKV(etcdCli), "/cloudnet"))
				if collector {
					go matrix.NewEtcdCollector(etcdCli, "/cloudnet", 10*time.Second, nil).Run(ctx)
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
			if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1:8443", "HTTP listen address")
	cmd.Flags().StringVar(&adminToken, "admin-token", "admin", "admin bearer token")
	cmd.Flags().StringVar(&etcd, "etcd", "", "comma-separated etcd endpoints advertised to nodes")
	cmd.Flags().StringVar(&tokenNode, "issue-token-for", "proxy-1", "print a one-hour join token for this node at startup")
	cmd.Flags().BoolVar(&collector, "collector", true, "run the leader-elected matrix collector when --etcd is set")
	cmd.Flags().StringVar(&stateDir, "state-dir", "./var/mgr", "directory for the persisted CA")
	cmd.Flags().StringVar(&etcdCA, "etcd-ca", "", "etcd CA certificate PEM")
	cmd.Flags().StringVar(&etcdCert, "etcd-cert", "", "etcd client certificate PEM")
	cmd.Flags().StringVar(&etcdKey, "etcd-key", "", "etcd client key PEM")
	return cmd
}
