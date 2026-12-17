package config

import (
	"context"
	"strconv"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
)

// Store 将配置保存在 <prefix>/config/<key> 下。
type Store struct {
	kv     configstore.KV
	prefix string
}

// New 在给定的 etcd 前缀下创建一个配置存储。
func New(kv configstore.KV, prefix string) *Store {
	return &Store{
		kv:     kv,
		prefix: prefix,
	}
}

func (s *Store) key(key string) string { return s.prefix + "/config/" + key }

// Get 返回配置值以及该值是否存在。
func (s *Store) Get(ctx context.Context, key string) (string, bool, error) {
	return s.kv.Get(ctx, s.key(key))
}

// Put 存储一个配置值。
func (s *Store) Put(ctx context.Context, key, value string) error {
	return s.kv.Put(ctx, s.key(key), value)
}

// Delete 删除一个集群配置值。
func (s *Store) Delete(ctx context.Context, key string) error {
	return s.kv.Delete(ctx, s.key(key))
}

// Watch 以流的方式返回某个键的配置更新。
func (s *Store) Watch(ctx context.Context, key string) (<-chan string, error) {
	return s.kv.Watch(ctx, s.key(key))
}

// Seconds 将整数秒配置返回为时间间隔。
func (s *Store) Seconds(ctx context.Context, key string, def time.Duration) time.Duration {
	raw, ok, err := s.Get(ctx, key)
	if err != nil || !ok {
		return def
	}
	if _, known := Lookup(key); known {
		n, err := Parse(key, raw)
		if err != nil {
			return def
		}
		return time.Duration(n) * time.Second
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return def
	}
	return time.Duration(n) * time.Second
}

// Int 返回整数配置值。
func (s *Store) Int(ctx context.Context, key string, def int) int {
	raw, ok, err := s.Get(ctx, key)
	if err != nil || !ok {
		return def
	}
	if _, known := Lookup(key); known {
		n, err := Parse(key, raw)
		if err != nil {
			return def
		}
		return n
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return n
}
