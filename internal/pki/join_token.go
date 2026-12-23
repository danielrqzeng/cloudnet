package pki

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// JoinTokenClaims is the verified payload of a join JWT.
type JoinTokenClaims struct {
	ID      string
	Subject string
	Expiry  int64
}

// SignJoinToken issues a join JWT with the same claims as TokenStore.
func SignJoinToken(secret []byte, nodeID string, labels map[string]string, ttl time.Duration) (token, jti string, expiresAt int64, err error) {
	jti, err = randomID()
	if err != nil {
		return "", "", 0, err
	}
	now := time.Now()
	expiresAt = now.Add(ttl).Unix()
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
	token, err = tok.SignedString(secret)
	if err != nil {
		return "", "", 0, err
	}
	return token, jti, expiresAt, nil
}

// ParseJoinToken verifies a join JWT signature, audience, issuer, expiry and
// the requested node identity. It does not consume the JTI.
func ParseJoinToken(secret []byte, raw, nodeID string) (JoinTokenClaims, error) {
	claims := &joinClaims{}
	tok, err := jwt.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		if t.Method.Alg() != jwt.SigningMethodHS256.Alg() {
			return nil, fmt.Errorf("unexpected alg %s", t.Method.Alg())
		}
		return secret, nil
	}, jwt.WithAudience("join"), jwt.WithIssuer("cloudnet"))
	if err != nil || !tok.Valid {
		return JoinTokenClaims{}, fmt.Errorf("%w: %v", ErrTokenInvalid, err)
	}
	if claims.Subject != nodeID {
		return JoinTokenClaims{}, errors.New("join token subject mismatch")
	}
	if claims.ID == "" {
		return JoinTokenClaims{}, errors.New("join token missing jti")
	}
	exp := int64(0)
	if claims.ExpiresAt != nil {
		exp = claims.ExpiresAt.Unix()
	}
	return JoinTokenClaims{ID: claims.ID, Subject: claims.Subject, Expiry: exp}, nil
}

// HashJoinJTI returns the stable storage key for a JWT ID.
func HashJoinJTI(jti string) string { return hashJTI(jti) }
