package keybundle

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/yourorg/cloudnet/internal/tunnel"
)

type Key struct {
	ID     [8]byte
	Public ed25519.PublicKey
}

// Fetch loads active Ed25519 public keys from a mgr key-bundle URL.
func Fetch(ctx context.Context, url string) ([]ed25519.PublicKey, error) {
	keys, err := FetchWithIDs(ctx, url)
	if err != nil {
		return nil, err
	}
	out := make([]ed25519.PublicKey, 0, len(keys))
	for _, key := range keys {
		out = append(out, key.Public)
	}
	return out, nil
}

func FetchWithIDs(ctx context.Context, url string) ([]Key, error) {
	if url == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("key bundle: %s", resp.Status)
	}
	var body struct {
		Keys []struct {
			PublicKey string `json:"public_key"`
			Revoked   bool   `json:"revoked"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	out := make([]Key, 0, len(body.Keys))
	for _, key := range body.Keys {
		if key.Revoked {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(key.PublicKey)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			continue
		}
		pub := ed25519.PublicKey(raw)
		out = append(out, Key{ID: tunnel.KeyID(pub), Public: pub})
	}
	return out, nil
}
