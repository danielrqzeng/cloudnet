package main

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"fmt"

	"github.com/spf13/cobra"
)

func newSessionKeyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "session-key",
		Short: "Generate an X25519 session keypair",
		RunE: func(cmd *cobra.Command, args []string) error {
			priv, err := ecdh.X25519().GenerateKey(rand.Reader)
			if err != nil {
				return err
			}
			fmt.Printf("private: %s\n", base64.StdEncoding.EncodeToString(priv.Bytes()))
			fmt.Printf("public:  %s\n", base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()))
			return nil
		},
	}
}
