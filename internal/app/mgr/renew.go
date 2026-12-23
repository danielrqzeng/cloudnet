package appmgr

import (
	"context"
	"flag"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/renew"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// runRenew 向 mgr 续期节点证书；--watch 时按 interval 周期执行。
func runRenew(args []string) error {
	fs := flag.NewFlagSet(types.CommandRenew, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	mgrURL := fs.String("mgr", types.DefaultMgrURL, "mgr base URL")
	stateDir := fs.String("state-dir", "./var/node", "node state directory")
	force := fs.Bool("force", false, "renew even if not near expiry")
	watch := fs.Bool("watch", false, "run forever and renew periodically")
	interval := fs.Duration("interval", time.Hour, "renew check interval")
	before := fs.Duration("before", 24*time.Hour, "renew when less than this remains")
	mgrCA := fs.String("mgr-ca", "", "mgr HTTPS CA certificate")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	cfg := renew.Config{
		MgrURL:      *mgrURL,
		MgrCA:       *mgrCA,
		StateDir:    *stateDir,
		RenewBefore: *before,
		Interval:    *interval,
		Force:       *force,
	}
	// --watch 是常驻模式，否则只执行一次续期检查。
	if *watch {
		renew.Run(ctx, cfg)
		return nil
	}
	_, err := renew.Once(ctx, cfg)
	return err
}
