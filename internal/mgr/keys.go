package mgr

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yourorg/cloudnet/internal/tunnel"
)

type SessionKey struct {
	ID        string    `json:"id"`
	Role      string    `json:"role"`
	PublicKey string    `json:"public_key"`
	Created   time.Time `json:"created"`
	Revoked   bool      `json:"revoked,omitempty"`
}

type keyRegistry struct {
	mu   sync.Mutex
	keys map[string]SessionKey
}

func newKeyRegistry() *keyRegistry {
	return &keyRegistry{keys: make(map[string]SessionKey)}
}

func (k *keyRegistry) add(role string, pub []byte) (SessionKey, error) {
	if role != "endpoint" && role != "embed" {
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
	k.mu.Unlock()
	return key, nil
}

func (k *keyRegistry) list(role string) []SessionKey {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := make([]SessionKey, 0, len(k.keys))
	for _, key := range k.keys {
		if role == "" || key.Role == role {
			out = append(out, key)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

func (k *keyRegistry) revoke(id string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	key, ok := k.keys[id]
	if !ok {
		return false
	}
	key.Revoked = true
	k.keys[id] = key
	return true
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
