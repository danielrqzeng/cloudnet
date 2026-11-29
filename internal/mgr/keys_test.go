package mgr

import (
	"crypto/ed25519"
	"crypto/rand"
	"path/filepath"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/matrix"
)

func TestKeyRegistryPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys.json")
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	reg := newKeyRegistry(path)
	key, err := reg.add("embed", pub)
	if err != nil {
		t.Fatal(err)
	}
	loaded := newKeyRegistry(path)
	keys := loaded.list("embed")
	if len(keys) != 1 || keys[0].ID != key.ID || keys[0].Revoked {
		t.Fatalf("loaded %+v", keys)
	}
	if !loaded.revoke(key.ID) {
		t.Fatal("revoke failed")
	}
	reloaded := newKeyRegistry(path)
	keys = reloaded.list("embed")
	if len(keys) != 1 || !keys[0].Revoked {
		t.Fatalf("revoked %+v", keys)
	}
}

func TestKeyRegistryKV(t *testing.T) {
	kv := matrix.NewMemoryKV()
	reg := newKVKeyRegistry(kv, "/cloudnet")
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := reg.add("endpoint", pub)
	if err != nil {
		t.Fatal(err)
	}
	reloaded := newKVKeyRegistry(kv, "/cloudnet")
	keys := reloaded.list("endpoint")
	if len(keys) != 1 || keys[0].ID != key.ID {
		t.Fatalf("keys %+v", keys)
	}
	if !reloaded.revoke(key.ID) {
		t.Fatal("revoke failed")
	}
	keys = newKVKeyRegistry(kv, "/cloudnet").list("endpoint")
	if len(keys) != 1 || !keys[0].Revoked {
		t.Fatalf("revoked %+v", keys)
	}
}
