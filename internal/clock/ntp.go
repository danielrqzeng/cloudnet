package clock

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

const ntpEpochOffset = 2208988800 // 1900 年到 1970 年之间的秒数

// ErrNoNTPServer 在需要 NTP 但未配置服务器时返回。
var ErrNoNTPServer = errors.New("ntpServer is required")

// NTPClock 将 NTP 测得的偏移量应用到主机时钟。如果后续同步失败，
// 它会保留上一次的偏移量。
type NTPClock struct {
	server   string
	interval time.Duration
	timeout  time.Duration

	mu       sync.RWMutex
	offset   time.Duration
	lastSync time.Time
	lastErr  error
}

// NewNTP 创建一个 NTP 时钟；interval 默认为一分钟。
func NewNTP(server string, interval time.Duration) *NTPClock {
	if interval <= 0 {
		interval = time.Minute
	}
	return &NTPClock{
		server:   server,
		interval: interval,
		timeout:  3 * time.Second,
	}
}

// Now 返回主机时间加上最新的 NTP 偏移量。
func (c *NTPClock) Now() time.Time {
	c.mu.RLock()
	offset := c.offset
	c.mu.RUnlock()
	return time.Now().UTC().Add(offset)
}

// Offset 返回最近应用的 NTP 偏移量。
func (c *NTPClock) Offset() time.Duration {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.offset
}

// LastSync 返回最近一次成功同步的时间。
func (c *NTPClock) LastSync() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastSync
}

// LastError 返回最近一次同步错误。
func (c *NTPClock) LastError() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastErr
}

// StartRequired 校验并执行服务进程必需的启动对时。
// 未配置服务器或首次同步失败都返回错误，调用方必须中止启动。
func StartRequired(ctx context.Context, server string, interval time.Duration) (*NTPClock, error) {
	server = strings.TrimSpace(server)
	if server == "" {
		return nil, ErrNoNTPServer
	}
	c := NewNTP(server, interval)
	if err := c.Run(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

// Run 执行必需的启动同步。如果失败，
// 调用方必须中止启动。后续的周期性失败会被忽略。
func (c *NTPClock) Run(ctx context.Context) error {
	if err := c.Sync(ctx); err != nil {
		return err
	}
	go c.loop(ctx)
	return nil
}

// Start 保留给显式希望尽力而为启动的调用方。
func (c *NTPClock) Start(ctx context.Context) {
	_ = c.Run(ctx)
}

func (c *NTPClock) loop(ctx context.Context) {
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = c.Sync(ctx)
		}
	}
}

// Sync 查询配置的 NTP 服务器并更新偏移量。
func (c *NTPClock) Sync(ctx context.Context) error {
	if c.server == "" {
		return ErrNoNTPServer
	}
	offset, err := query(ctx, c.server, c.timeout)
	c.mu.Lock()
	c.lastErr = err
	if err == nil {
		c.offset = offset
		c.lastSync = time.Now().UTC()
	}
	c.mu.Unlock()
	return err
}

func query(ctx context.Context, server string, timeout time.Duration) (time.Duration, error) {
	var d net.Dialer
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	addr := server
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(server, "123")
	}
	conn, err := d.DialContext(dctx, "udp", addr)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	req := make([]byte, 48)
	req[0] = 0x1b // LI=0，version=3，mode=client（客户端）
	t1 := time.Now()
	if _, err := conn.Write(req); err != nil {
		return 0, err
	}
	if _, err := conn.Read(req); err != nil {
		return 0, err
	}
	t4 := time.Now()
	if len(req) < 48 || req[0]&0x7 != 4 {
		return 0, fmt.Errorf("clock: invalid ntp response")
	}
	if req[1] == 0 || req[1] > 15 {
		return 0, fmt.Errorf("clock: invalid ntp stratum %d", req[1])
	}
	t2 := ntpTime(binary.BigEndian.Uint32(req[32:36]), binary.BigEndian.Uint32(req[36:40]))
	t3 := ntpTime(binary.BigEndian.Uint32(req[40:44]), binary.BigEndian.Uint32(req[44:48]))
	if t2.IsZero() || t3.IsZero() {
		return 0, fmt.Errorf("clock: empty ntp timestamps")
	}
	// t1/t4 是本地发送/接收时刻，t2/t3 是服务器接收/发送时刻。
	// 偏移量估计会抵消路径延迟。
	return computeOffset(t1, t2, t3, t4), nil
}

// computeOffset 返回一次 SNTP 交换的 ((t2-t1)+(t3-t4))/2。
func computeOffset(t1, t2, t3, t4 time.Time) time.Duration {
	return ((t2.Sub(t1)) + (t3.Sub(t4))) / 2
}

func ntpTime(seconds, fraction uint32) time.Time {
	if seconds == 0 {
		return time.Time{}
	}
	nsec := int64(fraction) * 1e9 >> 32
	return time.Unix(int64(seconds)-ntpEpochOffset, nsec).UTC()
}
