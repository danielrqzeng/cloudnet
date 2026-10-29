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
	)
	cmd := &cobra.Command{
		Use:   "mgr",
		Short: "Run the management API and certificate issuer",
		RunE: func(cmd *cobra.Command, args []string) error {
			ca, err := pki.NewCA("cloudnet-mgr")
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
			if len(endpoints) > 0 {
				es, err := registry.NewEtcd(endpoints, "/cloudnet")
				if err != nil {
					return err
				}
				defer es.Close()
				store = es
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
	return cmd
}
