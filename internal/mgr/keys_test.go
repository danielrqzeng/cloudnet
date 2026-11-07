package mgr

import (
	"crypto/ed25519"
	"crypto/rand"
	"path/filepath"
	"testing"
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
