// Package clock provides a single application time source.
package clock

import "time"

// Clock is the application's wall-clock source.
type Clock interface {
	Now() time.Time
}

// System uses the host clock.
type System struct{}

func (System) Now() time.Time { return time.Now().UTC() }
