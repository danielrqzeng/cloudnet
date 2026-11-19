package appmgr

import (
	"io"
	"log"
	"net"

	"github.com/spf13/cobra"
)

func newEchoCmd() *cobra.Command {
	var listen string
	cmd := &cobra.Command{
		Use:   "echo",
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
	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1:9000", "TCP listen address")
	return cmd
}
