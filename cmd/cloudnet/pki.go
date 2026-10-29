package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/yourorg/cloudnet/internal/pki"
)

func newPKICmd() *cobra.Command {
	var dir, nodes string
	cmd := &cobra.Command{
		Use:   "pki",
		Short: "Generate a demo CA and node certificates",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
			ca, err := pki.NewCA("cloudnet-demo")
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(dir, "ca.pem"), ca.CertPEM, 0o644); err != nil {
				return err
			}
			for _, id := range strings.Split(nodes, ",") {
				id = strings.TrimSpace(id)
				if id == "" {
					continue
				}
				key, csr, err := pki.NewCSR(id)
				if err != nil {
					return err
				}
				certPEM, err := ca.Issue(csr, id, 30*24*time.Hour)
				if err != nil {
					return err
				}
				keyDER, err := marshalKey(key)
				if err != nil {
					return err
				}
				if err := os.WriteFile(filepath.Join(dir, id+".pem"), certPEM, 0o644); err != nil {
					return err
				}
				if err := os.WriteFile(filepath.Join(dir, id+"-key.pem"), keyDER, 0o600); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "./deploy/demo/certs", "output directory")
	cmd.Flags().StringVar(&nodes, "nodes", "proxy-1,proxy-2", "comma-separated node ids")
	return cmd
}
