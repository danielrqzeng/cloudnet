package trafficstats

import (
	"context"
	"log"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
)

// RunFlusher 每 5 分钟把 Collector 写入 KV，退出时再尽力写一次。
// interval <= 0 时使用一个桶的长度。
func RunFlusher(ctx context.Context, c *Collector, kv configstore.KV, prefix string, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			flushCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = c.Flush(flushCtx, kv, prefix, time.Now())
			cancel()
			return
		case now := <-ticker.C:
			if err := c.Flush(ctx, kv, prefix, now); err != nil {
				log.Printf("traffic flush node=%d: %v", c.node, err)
			}
		}
	}
}
