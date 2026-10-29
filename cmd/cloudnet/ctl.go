package main

import (
	"fmt"
	"io"
	"net/http"

	"github.com/spf13/cobra"
)

func newCtlCmd() *cobra.Command {
	var mgrURL string
	cmd := &cobra.Command{
		Use:   "ctl",
		Short: "Query the management API",
	}
	nodes := &cobra.Command{
		Use:   "nodes",
		Short: "List registered nodes",
		RunE: func(cmd *cobra.Command, args []string) error {
			resp, err := http.Get(mgrURL + "/api/v1/nodes")
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			_, err = io.Copy(cmd.OutOrStdout(), resp.Body)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout())
			return nil
		},
	}
	cmd.PersistentFlags().StringVar(&mgrURL, "mgr", "http://127.0.0.1:8443", "mgr base URL")
	cmd.AddCommand(nodes)
	return cmd
}
