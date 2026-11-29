package appmgr

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/spf13/cobra"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

func newCtlCmd() *cobra.Command {
	var (
		mgrURL string
		token  string
	)
	cmd := &cobra.Command{
		Use:   types.CommandCtl,
		Short: "Query and administer the management API",
	}
	cmd.PersistentFlags().StringVar(&mgrURL, "mgr", types.DefaultMgrURL, "mgr base URL")
	cmd.PersistentFlags().StringVar(&token, "token", "", "admin bearer token")

	get := func(path string) error {
		resp, err := http.Get(mgrURL + path)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			return fmt.Errorf("%s: %s", resp.Status, msg)
		}
		_, err = io.Copy(os.Stdout, resp.Body)
		if err == nil {
			fmt.Println()
		}
		return err
	}
	admin := func(method, path string, body any, out io.Writer) error {
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				return err
			}
		}
		req, err := http.NewRequest(method, mgrURL+path, &buf)
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			return fmt.Errorf("%s: %s", resp.Status, msg)
		}
		_, err = io.Copy(out, resp.Body)
		return err
	}

	cmd.AddCommand(&cobra.Command{
		Use:   types.CommandNodes,
		Short: "List registered nodes",
		RunE:  func(cmd *cobra.Command, args []string) error { return get("/api/v1/nodes") },
	})
	cmd.AddCommand(&cobra.Command{
		Use:   types.CommandTopology,
		Short: "Show the topology matrix",
		RunE:  func(cmd *cobra.Command, args []string) error { return get("/api/v1/topology") },
	})
	var sessionLimit int
	sessions := &cobra.Command{
		Use:   types.CommandSessions,
		Short: "Show recent data-channel summaries",
		RunE: func(cmd *cobra.Command, args []string) error {
			return get(fmt.Sprintf("/api/v1/sessions?limit=%d", sessionLimit))
		},
	}
	sessions.Flags().IntVar(&sessionLimit, "limit", 20, "max sessions")
	cmd.AddCommand(sessions)

	var keyRole string
	keys := &cobra.Command{Use: types.CommandKeys, Short: "Manage trusted session signing keys"}
	keysList := &cobra.Command{
		Use: types.CommandList, Short: "List trusted session keys",
		RunE: func(cmd *cobra.Command, args []string) error {
			return get("/api/v1/session-keys?role=" + keyRole)
		},
	}
	keysList.Flags().StringVar(&keyRole, "role", "", "filter role (endpoint|embed)")
	keysAdd := &cobra.Command{
		Use: types.CommandAdd + " <role> <base64-public-key>", Short: "Trust a session signing key",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return admin("POST", "/api/v1/session-keys", map[string]string{
				"role": args[0], "public_key": args[1],
			}, os.Stdout)
		},
	}
	keysRevoke := &cobra.Command{
		Use: types.CommandRevoke + " <id>", Short: "Revoke a trusted session key",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return admin("DELETE", "/api/v1/session-keys/"+args[0], nil, os.Stdout)
		},
	}
	keys.AddCommand(keysList, keysAdd, keysRevoke)
	cmd.AddCommand(keys)

	configCmd := &cobra.Command{Use: types.CommandConfig, Short: "Get or set configuration"}
	configCmd.AddCommand(&cobra.Command{
		Use:   types.CommandGet + " KEY",
		Short: "Read a config value",
		Args:  cobra.ExactArgs(1),
		RunE:  func(cmd *cobra.Command, args []string) error { return get("/api/v1/config/" + args[0]) },
	})
	configCmd.AddCommand(&cobra.Command{
		Use:   types.CommandSet + " KEY VALUE",
		Short: "Write a config value",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return admin(http.MethodPut, "/api/v1/config/"+args[0], map[string]string{"value": args[1]}, cmd.OutOrStdout())
		},
	})
	cmd.AddCommand(configCmd)

	var ttl int
	issue := &cobra.Command{
		Use:   types.CommandIssueToken + " NODE_ID",
		Short: "Issue a one-time join token",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return admin(http.MethodPost, "/api/v1/join-tokens",
				map[string]any{"node_id": args[0], "ttl_seconds": ttl}, cmd.OutOrStdout())
		},
	}
	issue.Flags().IntVar(&ttl, "ttl", 3600, "token TTL seconds")
	cmd.AddCommand(issue)

	cmd.AddCommand(&cobra.Command{
		Use:   types.CommandRevoke + " SERIAL",
		Short: "Revoke a certificate serial (hex)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return admin(http.MethodPost, "/api/v1/revoke", map[string]string{"serial": args[0]}, cmd.OutOrStdout())
		},
	})

	var crlOut string
	crl := &cobra.Command{
		Use:   types.CommandCRL,
		Short: "Download the CRL",
		RunE: func(cmd *cobra.Command, args []string) error {
			resp, err := http.Get(mgrURL + "/api/v1/crl")
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
				return fmt.Errorf("%s: %s", resp.Status, msg)
			}
			if crlOut == "" {
				_, err = io.Copy(cmd.OutOrStdout(), resp.Body)
				return err
			}
			data, err := io.ReadAll(resp.Body)
			if err != nil {
				return err
			}
			return os.WriteFile(crlOut, data, 0o644)
		},
	}
	crl.Flags().StringVar(&crlOut, "out", "", "write CRL to this file")
	cmd.AddCommand(crl)

	return cmd
}
