package appmgr

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

func newSessionKeyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   types.CommandSessionKey,
		Short: "Generate an X25519 session keypair",
		RunE: func(cmd *cobra.Command, args []string) error {
			priv, err := ecdh.X25519().GenerateKey(rand.Reader)
			if err != nil {
				return err
			}
			signPub, signPriv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				return err
			}
			fmt.Printf("private: %s\n", base64.StdEncoding.EncodeToString(priv.Bytes()))
			fmt.Printf("public:  %s\n", base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()))
			fmt.Printf("signing-private: %s\n", base64.StdEncoding.EncodeToString(signPriv))
			fmt.Printf("signing-public:  %s\n", base64.StdEncoding.EncodeToString(signPub))
			return nil
		},
	}
}
