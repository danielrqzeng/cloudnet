package clock

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

const ntpEpochOffset = 2208988800 // seconds between 1900 and 1970

// ErrNoNTPServer is returned when NTP is required but no server is configured.
var ErrNoNTPServer = errors.New("clock: no ntp server")

// NTPClock applies an NTP-measured offset to the host clock. It keeps the
// previous offset if a later sync fails.
type NTPClock struct {
	server   string
	interval time.Duration
	timeout  time.Duration

	mu       sync.RWMutex
	offset   time.Duration
	lastSync time.Time
	lastErr  error
}

// NewNTP creates an NTP clock; interval defaults to one minute.
func NewNTP(server string, interval time.Duration) *NTPClock {
	if interval <= 0 {
		interval = time.Minute
	}
	return &NTPClock{server: server, interval: interval, timeout: 3 * time.Second}
}

// Now returns the host time plus the latest NTP offset.
func (c *NTPClock) Now() time.Time {
	c.mu.RLock()
	offset := c.offset
	c.mu.RUnlock()
	return time.Now().UTC().Add(offset)
}

// Offset returns the latest applied NTP offset.
func (c *NTPClock) Offset() time.Duration {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.offset
}

// LastSync returns the time of the last successful sync.
func (c *NTPClock) LastSync() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastSync
}

// LastError returns the last sync error.
func (c *NTPClock) LastError() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastErr
}

// Run performs the mandatory startup synchronization. If it fails, the
// caller must abort startup. Later periodic failures are ignored.
// Run performs the mandatory startup sync and then resyncs periodically.
func (c *NTPClock) Run(ctx context.Context) error {
	if err := c.Sync(ctx); err != nil {
		return err
	}
	go c.loop(ctx)
	return nil
}

// Start is kept for callers that explicitly want best-effort startup.
// Start performs a best-effort startup sync in the background.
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

// Sync queries the configured NTP server and updates the offset.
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
	conn, err := d.DialContext(dctx, "udp", net.JoinHostPort(server, "123"))
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	req := make([]byte, 48)
	req[0] = 0x1b // LI=0, version=3, mode=client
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
	// t1/t4 are local send/receive instants, t2/t3 are server receive/send.
	// The offset estimate cancels the path delay.
	return computeOffset(t1, t2, t3, t4), nil
}

// computeOffset returns ((t2-t1)+(t3-t4))/2 for an SNTP exchange.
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
