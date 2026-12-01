package configfile

import (
	"os"
	"path/filepath"
	"testing"
)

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

func TestLoadIntoStruct(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.yaml")
	if err := os.WriteFile(path, []byte("listen: ${TEST_LISTEN}\nnodeID: 7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_LISTEN", "0.0.0.0:18080")
	var out struct {
		Listen string `yaml:"listen"`
		NodeID uint32 `yaml:"nodeID"`
	}
	if err := LoadInto(path, &out); err != nil {
		t.Fatal(err)
	}
	if out.Listen != "0.0.0.0:18080" || out.NodeID != 7 {
		t.Fatalf("got %+v", out)
	}
}
