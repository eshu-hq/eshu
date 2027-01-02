// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sandbox

import "bytes"

// EffectiveLimit returns value when it is positive and fallback otherwise, so
// a zero-valued runner field selects the documented default bound.
func EffectiveLimit(value, fallback int64) int64 {
	if value <= 0 {
		return fallback
	}
	return value
}

// LimitedBuffer is an io.Writer that keeps at most limit bytes and counts every
// byte offered, so an oversize stream fails closed with the observed size. It
// never returns a short write, so the child process is not killed by a broken
// pipe while the host decides the verdict. It is not safe for concurrent use.
type LimitedBuffer struct {
	limit     int64
	buffer    bytes.Buffer
	truncated bool
	total     int64
}

// NewLimitedBuffer returns a LimitedBuffer holding at most limit bytes. A
// non-positive limit keeps nothing and reports truncation on the first write.
func NewLimitedBuffer(limit int64) *LimitedBuffer {
	return &LimitedBuffer{limit: limit}
}

// Write keeps bytes up to the limit and counts all of them toward Total.
func (b *LimitedBuffer) Write(payload []byte) (int, error) {
	b.total += int64(len(payload))
	if b.limit <= 0 {
		b.truncated = true
		return len(payload), nil
	}
	remaining := int(b.limit) - b.buffer.Len()
	if remaining <= 0 {
		b.truncated = true
		return len(payload), nil
	}
	if len(payload) > remaining {
		b.truncated = true
		_, _ = b.buffer.Write(payload[:remaining])
		return len(payload), nil
	}
	_, _ = b.buffer.Write(payload)
	return len(payload), nil
}

// Total returns every byte offered to Write, including bytes past the limit.
func (b *LimitedBuffer) Total() int64 { return b.total }

// Bytes returns the retained bytes.
func (b *LimitedBuffer) Bytes() []byte { return b.buffer.Bytes() }

// Len returns the number of retained bytes.
func (b *LimitedBuffer) Len() int { return b.buffer.Len() }

// Limit returns the configured retention limit.
func (b *LimitedBuffer) Limit() int64 { return b.limit }

// Truncated reports whether any byte was dropped because of the limit.
func (b *LimitedBuffer) Truncated() bool { return b.truncated }
