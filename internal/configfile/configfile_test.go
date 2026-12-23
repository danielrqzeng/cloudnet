package configfile

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
)

func TestLoadRendersEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.yaml")
	if err := os.WriteFile(path, []byte("listen: ${TEST_LISTEN}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_LISTEN", "127.0.0.1:9999")
	if err := Load(path); err != nil {
		t.Fatal(err)
	}
	if got := viper.GetString("listen"); got != "127.0.0.1:9999" {
		t.Fatalf("listen = %q", got)
	}
}

func TestLoadScalarGetters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.yaml")
	if err := os.WriteFile(path, []byte("listen: ${TEST_LISTEN}\nnodeID: ${TEST_NODE_ID}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_LISTEN", "0.0.0.0:18080")
	t.Setenv("TEST_NODE_ID", "7")
	if err := Load(path); err != nil {
		t.Fatal(err)
	}
	if got := viper.GetString("listen"); got != "0.0.0.0:18080" {
		t.Fatalf("listen = %q", got)
	}
	if got := viper.GetUint32("nodeID"); got != 7 {
		t.Fatalf("nodeID = %d", got)
	}
}
