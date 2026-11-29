package appmgr

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/danielrqzeng/cloudnet/internal/types"

	"github.com/danielrqzeng/cloudnet/internal/join"
	"github.com/danielrqzeng/cloudnet/internal/model"
)

func newJoinCmd() *cobra.Command {
	var (
		mgrURL   string
		token    string
		nodeID   string
		index    uint32
		scheme   string
		external string
		internal string
		stateDir string
		mgrCA    string
	)
	cmd := &cobra.Command{
		Use:   types.CommandJoin,
		Short: "Join a network with a one-time JWT and write node certificates",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			return join.Run(ctx, join.Config{
				MgrURL: mgrURL, Token: token, NodeID: nodeID, Index: index,
				Inner:    model.Inner{Scheme: scheme, ExternalAddr: external, InternalAddr: internal},
				StateDir: stateDir, MgrCA: mgrCA,
			})
		},
	}
	cmd.Flags().StringVar(&mgrURL, "mgr", types.DefaultMgrURL, "mgr base URL")
	cmd.Flags().StringVar(&token, "token", os.Getenv("CLOUDNET_JOIN_TOKEN"), "one-time join token")
	cmd.Flags().StringVar(&nodeID, "node-id", "", "node id")
	cmd.Flags().Uint32Var(&index, "index", 1, "numeric node index")
	cmd.Flags().StringVar(&scheme, "scheme", types.TransportQUIC, "inner transport: quic or tcp")
	cmd.Flags().StringVar(&external, "external", "", "external address (ip:port)")
	cmd.Flags().StringVar(&internal, "internal", "", "internal address (ip:port)")
	cmd.Flags().StringVar(&stateDir, "state-dir", "./var/node", "output directory for certs")
	cmd.Flags().StringVar(&mgrCA, "mgr-ca", "", "mgr HTTPS CA certificate")
	return cmd
}
