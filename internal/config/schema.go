package config

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

// Definition 描述一个允许通过集群配置修改的整数秒配置项。
type Definition struct {
	Key        string
	Min        int
	Max        int
	Default    int
	HasDefault bool
}

// Definitions 是 mgr 页面和节点配置 URL 唯一允许写入的 key 集合。
var Definitions = map[string]Definition{
	types.ConfigProbeIntervalSecond:     {Key: types.ConfigProbeIntervalSecond, Min: 1, Max: 3600},
	types.ConfigPathProbeIntervalSecond: {Key: types.ConfigPathProbeIntervalSecond, Min: 1, Max: 3600},
	types.ConfigDrainDefaultSecond:      {Key: types.ConfigDrainDefaultSecond, Min: 30, Max: 86400, Default: 300, HasDefault: true},
}

// Lookup 返回已知配置项的定义。
func Lookup(key string) (Definition, bool) {
	def, ok := Definitions[key]
	return def, ok
}

// Parse 解析并校验一个已知配置项。它只接受十进制整数。
func Parse(key, raw string) (int, error) {
	def, ok := Lookup(key)
	if !ok {
		return 0, fmt.Errorf("unknown config key %q", key)
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("config %s must be an integer: %w", key, err)
	}
	if n < def.Min || n > def.Max {
		return 0, fmt.Errorf("config %s=%d out of range [%d,%d]", key, n, def.Min, def.Max)
	}
	return n, nil
}

// Validate 校验配置项和它的原始值。
func Validate(key, raw string) error {
	_, err := Parse(key, raw)
	return err
}

// WatchSeconds 持续观察一个已知的整数秒配置项。缺失、删除或非法值都不会破坏调用方
// 当前的有效值；删除会恢复调用方给定的本地默认值。Watch channel 断开后自动重订阅。
func WatchSeconds(ctx context.Context, store *Store, key string, fallback time.Duration,
	onChange func(time.Duration), onInvalid func(raw string, err error)) {
	if store == nil {
		return
	}
	_, ok := Lookup(key)
	if !ok {
		if onInvalid != nil {
			onInvalid("", fmt.Errorf("unknown config key %q", key))
		}
		return
	}
	var lastRaw string
	haveLast := false
	applyRaw := func(raw string) {
		if haveLast && raw == lastRaw {
			return
		}
		lastRaw = raw
		haveLast = true
		if raw == "" {
			if onChange != nil {
				onChange(fallback)
			}
			return
		}
		n, err := Parse(key, raw)
		if err != nil {
			if onInvalid != nil {
				onInvalid(raw, err)
			}
			return
		}
		if onChange != nil {
			onChange(time.Duration(n) * time.Second)
		}
	}

	readCurrent := func() {
		raw, exists, err := store.Get(ctx, key)
		if err != nil {
			if onInvalid != nil {
				onInvalid("", err)
			}
			return
		}
		if !exists {
			applyRaw("")
			return
		}
		applyRaw(raw)
	}

	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		ch, err := store.Watch(ctx, key)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if onInvalid != nil {
				onInvalid("", err)
			}
			if !sleepContext(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}
		backoff = time.Second
		// Re-read after subscribing: a delete/change between an earlier read
		// and Watch registration would otherwise be lost forever.
		readCurrent()
		closed := false
		for !closed {
			select {
			case <-ctx.Done():
				return
			case value, ok := <-ch:
				if !ok {
					closed = true
					continue
				}
				applyRaw(value)
			}
		}
		if ctx.Err() != nil {
			return
		}
		if !sleepContext(ctx, backoff) {
			return
		}
		backoff = nextBackoff(backoff)
	}
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func nextBackoff(d time.Duration) time.Duration {
	d *= 2
	if d > 30*time.Second {
		return 30 * time.Second
	}
	return d
}
