package appmgr

import (
	"io"
	"log"
	"net"

	"github.com/spf13/cobra"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

func newEchoCmd() *cobra.Command {
	var listen string
	cmd := &cobra.Command{
		Use:   types.CommandEcho,
		Short: "Run a TCP echo backend for demos",
		RunE: func(cmd *cobra.Command, args []string) error {
			ln, err := net.Listen("tcp", listen)
			if err != nil {
				return err
			}
			defer ln.Close()
			log.Printf("echo listening on %s", listen)
			for {
				c, err := ln.Accept()
				if err != nil {
					return err
				}
				go func() {
					defer c.Close()
					_, _ = io.Copy(c, c)
				}()
			}
		},
	}
	cmd.Flags().StringVar(&listen, "listen", types.DefaultEchoListen, "TCP listen address")
	return cmd
}
