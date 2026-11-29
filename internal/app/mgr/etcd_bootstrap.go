package appmgr

import (
	"context"
	"log"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/danielrqzeng/cloudnet/internal/types"

	"github.com/danielrqzeng/cloudnet/internal/etcdrbac"
	"github.com/danielrqzeng/cloudnet/internal/etcdutil"
)

func newEtcdBootstrapCmd() *cobra.Command {
	var (
		endpoints string
		caFile    string
		certFile  string
		keyFile   string
		rootUser  string
		rootPass  string
	)
	cmd := &cobra.Command{
		Use:   types.CommandEtcdBootstrap,
		Short: "Create the etcd root user and enable auth (run once)",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			cli, err := etcdutil.New(strings.Split(endpoints, ","), caFile, certFile, keyFile)
			if err != nil {
				return err
			}
			defer cli.Close()
			if err := etcdrbac.Bootstrap(ctx, cli, rootUser, rootPass); err != nil {
				return err
			}
			log.Printf("etcd auth enabled; root user %q created", rootUser)
			return nil
		},
	}
	cmd.Flags().StringVar(&endpoints, "etcd", types.DefaultEtcdEndpoint, "comma-separated etcd endpoints")
	cmd.Flags().StringVar(&caFile, "etcd-ca", "", "etcd CA certificate PEM")
	cmd.Flags().StringVar(&certFile, "etcd-cert", "", "etcd client certificate PEM")
	cmd.Flags().StringVar(&keyFile, "etcd-key", "", "etcd client key PEM")
	cmd.Flags().StringVar(&rootUser, "root-user", "root", "etcd root username")
	cmd.Flags().StringVar(&rootPass, "root-password", "", "etcd root password")
	return cmd
}
