// Package sessionwire implements the optional framed representation used when
// per-session telemetry is enabled. It is intentionally only used for TCP
// ingress streams; ordinary traffic remains an opaque byte stream.
package sessionwire

import (
	"encoding/binary"
	"io"
	"sync"
	"time"
)

const (
	headerSize = 12
	maxChunk   = 32 * 1024
)

// Conn adapts a raw stream to timestamped chunks. Read exposes only payload
// bytes, and calls onRead with the sender timestamp and payload size.
type Conn struct {
	stream io.ReadWriteCloser
	now    func() time.Time
	onRead func(sent int64, n int)

	writeMu sync.Mutex
	readMu  sync.Mutex
	buf     []byte
	eof     bool
}

func New(stream io.ReadWriteCloser, now func() time.Time, onRead func(sent int64, n int)) *Conn {
	if now == nil {
		now = time.Now
	}
	return &Conn{stream: stream, now: now, onRead: onRead}
}

func (c *Conn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if len(c.buf) == 0 {
		if c.eof {
			return 0, io.EOF
		}
		header := make([]byte, headerSize)
		if _, err := io.ReadFull(c.stream, header); err != nil {
			c.eof = true
			return 0, err
		}
		n := int(binary.BigEndian.Uint32(header[:4]))
		if n <= 0 || n > maxChunk {
			return 0, io.ErrUnexpectedEOF
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(c.stream, payload); err != nil {
			c.eof = true
			return 0, err
		}
		sent := int64(binary.BigEndian.Uint64(header[4:]))
		if c.onRead != nil && sent > 0 {
			c.onRead(sent, n)
		}
		c.buf = payload
	}
	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	return n, nil
}

func (c *Conn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	total := 0
	for len(p) > 0 {
		n := len(p)
		if n > maxChunk {
			n = maxChunk
		}
		header := make([]byte, headerSize)
		binary.BigEndian.PutUint32(header[:4], uint32(n))
		binary.BigEndian.PutUint64(header[4:], uint64(c.now().UnixNano()))
		if _, err := c.stream.Write(header); err != nil {
			return total, err
		}
		if _, err := c.stream.Write(p[:n]); err != nil {
			return total, err
		}
		total += n
		p = p[n:]
	}
	return total, nil
}

func (c *Conn) Close() error { return c.stream.Close() }

func (c *Conn) SetDeadline(t time.Time) error {
	if d, ok := c.stream.(interface{ SetDeadline(time.Time) error }); ok {
		return d.SetDeadline(t)
	}
	return nil
}

func (c *Conn) SetReadDeadline(t time.Time) error {
	if d, ok := c.stream.(interface{ SetReadDeadline(time.Time) error }); ok {
		return d.SetReadDeadline(t)
	}
	return nil
}

func (c *Conn) SetWriteDeadline(t time.Time) error {
	if d, ok := c.stream.(interface{ SetWriteDeadline(time.Time) error }); ok {
		return d.SetWriteDeadline(t)
	}
	return nil
}
