package pki

import (
	"context"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	clientv3 "go.etcd.io/etcd/client/v3"
)

// EtcdTokenStore shares one-time join tokens between mgr replicas.
type EtcdTokenStore struct {
	cli    *clientv3.Client
	prefix string
	secret []byte
}

// NewEtcdTokenStore creates an etcd-backed join-token store.
func NewEtcdTokenStore(cli *clientv3.Client, prefix string, secret []byte) *EtcdTokenStore {
	return &EtcdTokenStore{cli: cli, prefix: prefix, secret: secret}
}

// Issue creates a one-time join token.
func (s *EtcdTokenStore) Issue(nodeID string, labels map[string]string, ttl time.Duration) (string, error) {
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
	raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(s.secret)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	lease, err := s.cli.Grant(ctx, int64(ttl.Seconds())+1)
	if err != nil {
		return "", err
	}
	if _, err := s.cli.Put(ctx, s.key(jti), nodeID, clientv3.WithLease(lease.ID)); err != nil {
		return "", err
	}
	return raw, nil
}

// Consume validates and deletes a join token.
func (s *EtcdTokenStore) Consume(raw, nodeID string) error {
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
	if claims.Subject != nodeID || claims.ID == "" {
		return fmt.Errorf("%w: subject/jti mismatch", ErrTokenInvalid)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	key := s.key(claims.ID)
	resp, err := s.cli.Get(ctx, key)
	if err != nil {
		return err
	}
	if len(resp.Kvs) == 0 || string(resp.Kvs[0].Value) != nodeID {
		return ErrTokenUsed
	}
	txn, err := s.cli.Txn(ctx).
		If(clientv3.Compare(clientv3.Value(key), "=", nodeID)).
		Then(clientv3.OpDelete(key)).
		Commit()
	if err != nil {
		return err
	}
	if !txn.Succeeded {
		return ErrTokenUsed
	}
	return nil
}

func (s *EtcdTokenStore) key(jti string) string {
	return s.prefix + "/join-tokens/" + hashJTI(jti)
}
