// Package clock 提供唯一的应用时间源。
package clock

import "time"

// Clock 是应用的挂钟时间源。
type Clock interface {
	Now() time.Time
}

// System 使用主机时钟。
type System struct{}

// Now 返回当前主机的 UTC 时间。
func (System) Now() time.Time { return time.Now().UTC() }
