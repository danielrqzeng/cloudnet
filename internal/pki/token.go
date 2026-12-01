package pki

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var (
	ErrTokenInvalid = errors.New("invalid join token")
	ErrTokenUsed    = errors.New("join token already used")
)

// JoinTokens issues and consumes one-time join tokens.
type JoinTokens interface {
	Issue(nodeID string, labels map[string]string, ttl time.Duration) (string, error)
	Consume(raw, nodeID string) error
}

// TokenStore keeps join tokens in memory.
type TokenStore struct {
	mu     sync.Mutex
	secret []byte
	used   map[string]time.Time // jti hash -> expiry
}

// NewTokenStore creates an in-memory join-token store.
func NewTokenStore(secret []byte) *TokenStore {
	return &TokenStore{secret: secret, used: make(map[string]time.Time)}
}

type joinClaims struct {
	Labels map[string]string `json:"labels,omitempty"`
	jwt.RegisteredClaims
}

// Issue creates a one-time JWT bound to nodeID.
func (s *TokenStore) Issue(nodeID string, labels map[string]string, ttl time.Duration) (string, error) {
	jti, err := randomID()
	if err != nil {
		return "", err
	}
	now := time.Now()
	claims := joinClaims{
		Labels: labels,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        jti,
			Subject:   nodeID,
			Audience:  jwt.ClaimStrings{"join"},
			Issuer:    "cloudnet",
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	raw, err := tok.SignedString(s.secret)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.used[hashJTI(jti)] = now.Add(ttl)
	s.mu.Unlock()
	return raw, nil
}

// Consume verifies the JWT and atomically burns its jti.
func (s *TokenStore) Consume(raw, nodeID string) error {
	claims := &joinClaims{}
	tok, err := jwt.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		if t.Method.Alg() != jwt.SigningMethodHS256.Alg() {
			return nil, fmt.Errorf("unexpected alg %s", t.Method.Alg())
		}
		return s.secret, nil
	}, jwt.WithAudience("join"), jwt.WithIssuer("cloudnet"))
	if err != nil || !tok.Valid {
		return fmt.Errorf("%w: %v", ErrTokenInvalid, err)
	}
	if claims.Subject != nodeID {
		return fmt.Errorf("%w: subject mismatch", ErrTokenInvalid)
	}
	if claims.ID == "" {
		return fmt.Errorf("%w: missing jti", ErrTokenInvalid)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	key := hashJTI(claims.ID)
	exp, ok := s.used[key]
	if !ok {
		return ErrTokenUsed
	}
	delete(s.used, key)
	if time.Now().After(exp) {
		return fmt.Errorf("%w: expired", ErrTokenInvalid)
	}
	return nil
}

func hashJTI(jti string) string {
	sum := sha256.Sum256([]byte(jti))
	return hex.EncodeToString(sum[:])
}

func randomID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
