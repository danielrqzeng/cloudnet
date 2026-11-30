package configfile

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
)

func TestCamelToKebab(t *testing.T) {
	cases := map[string]string{
		"proxyIngress":  "proxy-ingress",
		"httpTLSCert":   "http-tls-cert",
		"httpRPS":       "http-rps",
		"keyBundleURL":  "key-bundle-url",
		"sessionDB":     "session-db",
		"routeTTL":      "route-ttl",
		"issueTokenFor": "issue-token-for",
	}
	for in, want := range cases {
		if got := camelToKebab(in); got != want {
			t.Fatalf("camelToKebab(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoadRendersEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.yaml")
	if err := os.WriteFile(path, []byte("listen: ${TEST_LISTEN}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_LISTEN", "127.0.0.1:9999")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg["listen"] != "127.0.0.1:9999" {
		t.Fatalf("listen = %v", cfg["listen"])
	}
}

func TestApplyKeepsCLIPrecedence(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	var ingress, bundle string
	cmd.Flags().StringVar(&ingress, "proxy-ingress", "default", "")
	cmd.Flags().StringVar(&bundle, "key-bundle-url", "", "")
	if err := cmd.Flags().Set("proxy-ingress", "cli:17000"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "app.yaml")
	body := "proxyIngress: file:17000\nkeyBundleURL: http://mgr/keys\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Apply(cmd, path); err != nil {
		t.Fatal(err)
	}
	if ingress != "cli:17000" {
		t.Fatalf("CLI should win, got %q", ingress)
	}
	if bundle != "http://mgr/keys" {
		t.Fatalf("bundle = %q", bundle)
	}
}
