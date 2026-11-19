package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	appendpoint "github.com/yourorg/cloudnet/internal/app/endpoint"
	appmgr "github.com/yourorg/cloudnet/internal/app/mgr"
	appproxy "github.com/yourorg/cloudnet/internal/app/proxy"
)

func main() {
	root := &cobra.Command{
		Use:   "cloudnet",
		Short: "CloudNet overlay network",
	}
	root.AddCommand(appmgr.NewCommand(), appproxy.NewCommand(), appendpoint.NewCommand(),
		newCtlCmd(), newPKICmd(), newEchoCmd(), newJoinCmd(), newRenewCmd(),
		newEtcdBootstrapCmd(), newVersionCmd(), newSessionKeyCmd(), newEmbedCmd())
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Println("cloudnet m0")
		},
	}
}
