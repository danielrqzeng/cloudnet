package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/yourorg/cloudnet/internal/proxy"
	"github.com/yourorg/cloudnet/internal/tunnel"
)

func newProxyCmd() *cobra.Command {
	var (
		nodeID         uint32
		listen         string
		peer           string
		ingress        string
		endpointSocket string
		certFile       string
		keyFile        string
		caFile         string
	)
	cmd := &cobra.Command{
		Use:   "proxy",
		Short: "Run a data-plane proxy",
		RunE: func(cmd *cobra.Command, args []string) error {
			certPEM, err := os.ReadFile(certFile)
			if err != nil {
				return err
			}
			keyPEM, err := os.ReadFile(keyFile)
			if err != nil {
				return err
			}
			caPEM, err := os.ReadFile(caFile)
			if err != nil {
				return err
			}
			serverTLS, err := tunnel.ServerTLS(certPEM, keyPEM, caPEM)
			if err != nil {
				return err
			}
			clientTLS, err := tunnel.ClientTLS(certPEM, keyPEM, caPEM)
			if err != nil {
				return err
			}
			p := proxy.New(proxy.Config{
				NodeID: nodeID, ListenAddr: listen, PeerAddr: peer,
				IngressAddr: ingress, EndpointSocket: endpointSocket,
				ServerTLS: serverTLS, ClientTLS: clientTLS,
			})
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			return p.Run(ctx)
		},
	}
	cmd.Flags().Uint32Var(&nodeID, "node-id", 1, "numeric node id")
	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1:4433", "QUIC listen address")
	cmd.Flags().StringVar(&peer, "peer", "", "peer QUIC address")
	cmd.Flags().StringVar(&ingress, "ingress", "127.0.0.1:17000", "local endpoint ingress address")
	cmd.Flags().StringVar(&endpointSocket, "endpoint-socket", "/tmp/cloudnet-endpoint.sock", "local endpoint UDS")
	cmd.Flags().StringVar(&certFile, "cert", "", "node certificate PEM")
	cmd.Flags().StringVar(&keyFile, "key", "", "node key PEM")
	cmd.Flags().StringVar(&caFile, "ca", "", "CA certificate PEM")
	return cmd
}
