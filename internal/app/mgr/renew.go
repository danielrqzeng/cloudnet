package appmgr

import (
	"context"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/danielrqzeng/cloudnet/internal/types"

	"github.com/danielrqzeng/cloudnet/internal/renew"
)

func newRenewCmd() *cobra.Command {
	var (
		mgrURL   string
		stateDir string
		force    bool
		watch    bool
		interval time.Duration
		before   time.Duration
		mgrCA    string
	)
	cmd := &cobra.Command{
		Use:   types.CommandRenew,
		Short: "Renew the node certificate before it expires",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			cfg := renew.Config{
				MgrURL: mgrURL, MgrCA: mgrCA, StateDir: stateDir,
				RenewBefore: before, Interval: interval, Force: force,
			}
			if watch {
				renew.Run(ctx, cfg)
				return nil
			}
			_, err := renew.Once(ctx, cfg)
			return err
		},
	}
	cmd.Flags().StringVar(&mgrURL, "mgr", types.DefaultMgrURL, "mgr base URL")
	cmd.Flags().StringVar(&stateDir, "state-dir", "./var/node", "node state directory")
	cmd.Flags().BoolVar(&force, "force", false, "renew even if not near expiry")
	cmd.Flags().BoolVar(&watch, "watch", false, "run forever and renew periodically")
	cmd.Flags().DurationVar(&interval, "interval", time.Hour, "renew check interval")
	cmd.Flags().DurationVar(&before, "before", 24*time.Hour, "renew when less than this remains")
	cmd.Flags().StringVar(&mgrCA, "mgr-ca", "", "mgr HTTPS CA certificate")
	return cmd
}
