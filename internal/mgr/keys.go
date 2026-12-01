package mgr

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// SessionKey is one trusted session signing key.
type SessionKey struct {
	// ID is the key identifier.
	ID string `json:"id"`
	// Role is endpoint or embed.
	Role string `json:"role"`
	// PublicKey is the base64 Ed25519 public key.
	PublicKey string `json:"public_key"`
	// Created is the registration time.
	Created time.Time `json:"created"`
	// Revoked marks the key unusable.
	Revoked bool `json:"revoked,omitempty"`
}

type keyRegistry struct {
	mu     sync.Mutex
	keys   map[string]SessionKey
	path   string
	kv     matrix.KV
	prefix string
}

func newKVKeyRegistry(kv matrix.KV, prefix string) *keyRegistry {
	return &keyRegistry{keys: make(map[string]SessionKey), kv: kv, prefix: prefix}
}

func newKeyRegistry(path string) *keyRegistry {
	k := &keyRegistry{keys: make(map[string]SessionKey), path: path}
	if path != "" {
		if raw, err := os.ReadFile(path); err == nil {
			var loaded []SessionKey
			if json.Unmarshal(raw, &loaded) == nil {
				for _, key := range loaded {
					k.keys[key.ID] = key
				}
			}
		}
	}
	return k
}

func (k *keyRegistry) saveLocked() error {
	if k.path == "" {
		return nil
	}
	out := make([]SessionKey, 0, len(k.keys))
	for _, key := range k.keys {
		out = append(out, key)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	tmp := k.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, k.path)
}

func (k *keyRegistry) add(role string, pub []byte) (SessionKey, error) {
	if role != types.RoleEndpoint && role != types.RoleEmbed {
		return SessionKey{}, errors.New("role must be endpoint or embed")
	}
	if len(pub) != ed25519.PublicKeySize {
		return SessionKey{}, errors.New("public key must be 32 bytes")
	}
	kid := tunnel.KeyID(pub)
	id := hex.EncodeToString(kid[:])
	key := SessionKey{
		ID: id, Role: role, PublicKey: base64.StdEncoding.EncodeToString(pub),
		Created: time.Now(),
	}
	k.mu.Lock()
	k.keys[id] = key
	var err error
	if k.kv != nil {
		raw, _ := json.Marshal(key)
		err = k.kv.Put(context.Background(), k.prefix+"/keys/"+id, string(raw))
	} else {
		err = k.saveLocked()
	}
	k.mu.Unlock()
	return key, err
}

func (k *keyRegistry) list(role string) []SessionKey {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.kv != nil {
		values, err := k.kv.List(context.Background(), k.prefix+"/keys/")
		if err == nil {
			k.keys = make(map[string]SessionKey, len(values))
			for _, raw := range values {
				var key SessionKey
				if json.Unmarshal([]byte(raw), &key) == nil {
					k.keys[key.ID] = key
				}
			}
		}
	}
	out := make([]SessionKey, 0, len(k.keys))
	for _, key := range k.keys {
		if role == "" || key.Role == role {
			out = append(out, key)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

func (k *keyRegistry) watch(ctx context.Context, role string) (<-chan []SessionKey, error) {
	if k.kv == nil {
		return nil, errors.New("no kv backend")
	}
	pw, ok := k.kv.(matrix.PrefixWatcher)
	if !ok {
		return nil, errors.New("kv backend does not support prefix watch")
	}
	events, err := pw.WatchPrefix(ctx, k.prefix+"/keys/")
	if err != nil {
		return nil, err
	}
	out := make(chan []SessionKey, 1)
	go func() {
		defer close(out)
		out <- k.list(role)
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-events:
				if !ok {
					return
				}
				select {
				case out <- k.list(role):
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

func (k *keyRegistry) revoke(id string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	key, ok := k.keys[id]
	if !ok && k.kv != nil {
		if raw, found, err := k.kv.Get(context.Background(), k.prefix+"/keys/"+id); err == nil && found {
			if json.Unmarshal([]byte(raw), &key) == nil {
				ok = true
			}
		}
	}
	if !ok {
		return false
	}
	key.Revoked = true
	k.keys[id] = key
	if k.kv != nil {
		raw, _ := json.Marshal(key)
		_ = k.kv.Put(context.Background(), k.prefix+"/keys/"+id, string(raw))
	} else {
		_ = k.saveLocked()
	}
	return true
}

func (s *Server) watchSessionKeys(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	role := strings.TrimSpace(r.URL.Query().Get("role"))
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	last := ""
	send := func(keys []SessionKey) bool {
		raw, _ := json.Marshal(map[string]any{"keys": keys})
		if string(raw) == last {
			return true
		}
		last = string(raw)
		_, err := fmt.Fprintf(w, "data: %s\n\n", raw)
		if err == nil {
			flusher.Flush()
		}
		return err == nil
	}

	if updates, err := s.keys.watch(r.Context(), role); err == nil {
		for keys := range updates {
			if !send(keys) {
				return
			}
		}
		return
	}

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if !send(s.keys.list(role)) {
				return
			}
		}
	}
}

func (s *Server) listSessionKeys(w http.ResponseWriter, r *http.Request) {
	role := strings.TrimSpace(r.URL.Query().Get("role"))
	writeJSON(w, http.StatusOK, map[string]any{"keys": s.keys.list(role)})
}

func (s *Server) addSessionKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Role      string `json:"role"`
		PublicKey string `json:"public_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	pub, err := base64.StdEncoding.DecodeString(req.PublicKey)
	if err != nil {
		writeError(w, http.StatusBadRequest, "public_key must be base64")
		return
	}
	key, err := s.keys.add(req.Role, pub)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, key)
}

func (s *Server) revokeSessionKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.keys.revoke(id) {
		writeError(w, http.StatusNotFound, "key not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "revoked": true})
}
