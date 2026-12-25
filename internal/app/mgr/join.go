package appmgr

import (
	"context"
	"flag"
	"os"
	"os/signal"
	"syscall"

	"github.com/danielrqzeng/cloudnet/internal/join"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// runJoin 用一次性 token 向 mgr 申请节点证书，并写入本地 state-dir。
func runJoin(args []string) error {
	fs := flag.NewFlagSet(types.CommandJoin, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	mgrURL := fs.String("mgr", types.DefaultMgrURL, "mgr base URL")
	token := fs.String("token", os.Getenv("CLOUDNET_JOIN_TOKEN"), "one-time join token")
	nodeID := fs.String("node-id", "", "node id")
	var index uint
	fs.UintVar(&index, "index", 0, "numeric node index (embed: 0 lets mgr allocate)")
	nodeType := fs.String("type", types.NodeTypeProxy, "node type: proxy, embed or mgr")
	scheme := fs.String("scheme", types.TransportQUIC, "inner transport: quic or tcp")
	external := fs.String("external", "", "external address (ip:port)")
	internal := fs.String("internal", "", "internal address (ip:port)")
	stateDir := fs.String("state-dir", "./var/node", "output directory for certs")
	mgrCA := fs.String("mgr-ca", "", "mgr HTTPS CA certificate")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return join.Run(ctx, join.Config{
		MgrURL: *mgrURL,
		Token:  *token,
		NodeID: *nodeID,
		Index:  uint32(index),
		Type:   *nodeType,
		Inner: model.Inner{
			Scheme:       *scheme,
			ExternalAddr: *external,
			InternalAddr: *internal,
		},
		StateDir: *stateDir,
		MgrCA:    *mgrCA,
	})
}
