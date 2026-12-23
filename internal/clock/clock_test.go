package clock

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestComputeOffset(t *testing.T) {
	t1 := time.Unix(100, 0)
	t2 := t1.Add(20 * time.Millisecond)
	t3 := t2.Add(5 * time.Millisecond)
	t4 := t1.Add(30 * time.Millisecond)
	if got := computeOffset(t1, t2, t3, t4); got != 75*time.Millisecond/10 {
		t.Fatalf("offset = %v", got)
	}
}

func TestNTPClockAppliesOffset(t *testing.T) {
	c := &NTPClock{offset: 150 * time.Millisecond}
	before := time.Now().UTC().Add(150 * time.Millisecond)
	got := c.Now()
	if got.Before(before.Add(-time.Second)) || got.After(before.Add(time.Second)) {
		t.Fatalf("now = %v, want around %v", got, before)
	}
}

func TestNTPTime(t *testing.T) {
	// 2020-01-01T00:00:00Z 对应的 NTP 秒数。
	sec := uint32(2208988800 + 1577836800)
	got := ntpTime(sec, 0)
	if got.UTC().Unix() != 1577836800 {
		t.Fatalf("got %v", got)
	}
}

func TestNTPRunFailsWithoutServer(t *testing.T) {
	c := NewNTP("", time.Minute)
	if err := c.Run(context.Background()); !errors.Is(err, ErrNoNTPServer) {
		t.Fatalf("Run() error = %v", err)
	}
}

func TestStartRequiredRejectsEmptyServer(t *testing.T) {
	if _, err := StartRequired(context.Background(), "  ", time.Minute); !errors.Is(err, ErrNoNTPServer) {
		t.Fatalf("StartRequired() error = %v", err)
	}
}
