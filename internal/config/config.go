package config

import (
	"context"
	"strconv"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/matrix"
)

// Store keeps configuration under <prefix>/config/<key>.
type Store struct {
	kv     matrix.KV
	prefix string
}

// New creates a configuration store under the given etcd prefix.
func New(kv matrix.KV, prefix string) *Store {
	return &Store{kv: kv, prefix: prefix}
}

func (s *Store) key(key string) string { return s.prefix + "/config/" + key }

// Get returns a configuration value and whether it exists.
func (s *Store) Get(ctx context.Context, key string) (string, bool, error) {
	return s.kv.Get(ctx, s.key(key))
}

// Put stores a configuration value.
func (s *Store) Put(ctx context.Context, key, value string) error {
	return s.kv.Put(ctx, s.key(key), value)
}

// Watch streams configuration updates for a key.
func (s *Store) Watch(ctx context.Context, key string) (<-chan string, error) {
	return s.kv.Watch(ctx, s.key(key))
}

// Seconds returns an integer-seconds configuration as a duration.
func (s *Store) Seconds(ctx context.Context, key string, def time.Duration) time.Duration {
	raw, ok, err := s.Get(ctx, key)
	if err != nil || !ok {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return def
	}
	return time.Duration(n) * time.Second
}

// Int returns an integer configuration value.
func (s *Store) Int(ctx context.Context, key string, def int) int {
	raw, ok, err := s.Get(ctx, key)
	if err != nil || !ok {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return n
}
