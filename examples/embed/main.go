package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/danielrqzeng/cloudnet/pkg/embed"
)

func newEmbedCmd() *cobra.Command {
	var (
		proxy         string
		nodeID        uint32
		port          uint16
		data          string
		endpointPub   string
		endpointSigns []string
		embedSign     string
		sessionKey    string
		keyBundleURL  string
		keyWatchURL   string
		timeout       time.Duration
	)
	cmd := &cobra.Command{
		Use:   "embed",
		Short: "Open a reliable embed session and send one payload",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := embed.Config{NodeID: 1, ProxyIngress: proxy, KeyBundleURL: keyBundleURL, KeyWatchURL: keyWatchURL}
			if endpointPub != "" {
				raw, err := base64.StdEncoding.DecodeString(endpointPub)
				if err != nil || len(raw) != 32 {
					return fmt.Errorf("endpoint-public-key must be base64 32 bytes")
				}
				cfg.EndpointPublicKey = raw
			}
			for _, value := range endpointSigns {
				raw, err := base64.StdEncoding.DecodeString(value)
				if err != nil || len(raw) != 32 {
					return fmt.Errorf("endpoint-signing-key must be base64 32 bytes")
				}
				cfg.EndpointSigningKeys = append(cfg.EndpointSigningKeys, raw)
			}
			if embedSign != "" {
				raw, err := base64.StdEncoding.DecodeString(embedSign)
				if err != nil || (len(raw) != 32 && len(raw) != 64) {
					return fmt.Errorf("embed-signing-key must be base64 32/64 bytes")
				}
				cfg.EmbedSigningKey = raw
			}
			if sessionKey != "" {
				raw, err := base64.StdEncoding.DecodeString(sessionKey)
				if err != nil || (len(raw) != 16 && len(raw) != 24 && len(raw) != 32) {
					return fmt.Errorf("session-key must be base64 16/24/32 bytes")
				}
				cfg.SessionKey = raw
			}
			node, err := embed.New(cfg)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			conn, err := node.DialSession(ctx, nodeID, port, []string{proxy})
			if err != nil {
				return err
			}
			defer conn.Close()
			if _, err := conn.Write([]byte(data)); err != nil {
				return err
			}
			out := make([]byte, len(data))
			if _, err := io.ReadFull(conn, out); err != nil {
				return err
			}
			fmt.Println(string(out))
			return nil
		},
	}
	cmd.Flags().StringVar(&proxy, "proxy", "127.0.0.1:17000", "proxy ingress")
	cmd.Flags().Uint32Var(&nodeID, "node", 2, "destination node id")
	cmd.Flags().Uint16Var(&port, "port", 9000, "destination service port")
	cmd.Flags().StringVar(&data, "data", "hello", "payload to send")
	cmd.Flags().StringVar(&endpointPub, "endpoint-public-key", "", "endpoint X25519 public key")
	cmd.Flags().StringArrayVar(&endpointSigns, "endpoint-signing-key", nil, "trusted endpoint Ed25519 public key (repeatable)")
	cmd.Flags().StringVar(&embedSign, "embed-signing-key", "", "embed Ed25519 signing key")
	cmd.Flags().StringVar(&sessionKey, "session-key", "", "optional PSK session key")
	cmd.Flags().StringVar(&keyBundleURL, "key-bundle-url", "", "mgr key bundle URL")
	cmd.Flags().StringVar(&keyWatchURL, "key-watch-url", "", "mgr key bundle SSE URL")
	cmd.Flags().DurationVar(&timeout, "timeout", 10*time.Second, "dial/read timeout")
	return cmd
}

func main() {
	if err := newEmbedCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
