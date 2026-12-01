package keybundle

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

// Key is one trusted session signing key.
type Key struct {
	// ID is the truncated key identifier.
	ID [8]byte
	// Public is the Ed25519 public key.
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

// FetchWithIDs downloads keys together with their identifiers.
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
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return parseKeys(raw), nil
}

func parseKeys(raw []byte) []Key {
	var body struct {
		Keys []struct {
			PublicKey string `json:"public_key"`
			Revoked   bool   `json:"revoked"`
		} `json:"keys"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return nil
	}
	out := make([]Key, 0, len(body.Keys))
	for _, key := range body.Keys {
		if key.Revoked {
			continue
		}
		rawKey, err := base64.StdEncoding.DecodeString(key.PublicKey)
		if err != nil || len(rawKey) != ed25519.PublicKeySize {
			continue
		}
		pub := ed25519.PublicKey(rawKey)
		out = append(out, Key{ID: tunnel.KeyID(pub), Public: pub})
	}
	return out
}

// Watch consumes the mgr SSE key bundle and invokes fn on every change.
func Watch(ctx context.Context, url string, fn func([]Key)) error {
	if url == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("key watch: %s", resp.Status)
	}
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		keys := parseKeys([]byte(strings.TrimPrefix(line, "data: ")))
		fn(keys)
	}
	return scanner.Err()
}
