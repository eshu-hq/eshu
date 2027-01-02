// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sandbox

import "testing"

// TestLimitedBufferCountsTotalBytesWritten proves the buffer reports every
// byte the child wrote across chunked writes, including bytes discarded past
// the limit, so an oversize failure can name the observed size.
func TestLimitedBufferCountsTotalBytesWritten(t *testing.T) {
	t.Parallel()

	buffer := NewLimitedBuffer(4)
	if n, _ := buffer.Write([]byte("0123456789")); n != 10 {
		t.Fatalf("Write() = %d, want 10", n)
	}
	if !buffer.Truncated() {
		t.Fatal("Truncated() = false, want true")
	}
	if got := buffer.Len(); got != 4 {
		t.Fatalf("Len() = %d, want 4", got)
	}
	if got := buffer.Total(); got != 10 {
		t.Fatalf("Total() = %d, want 10", got)
	}
	// A second chunked write must accumulate, not replace, the total.
	if n, _ := buffer.Write([]byte("abcdefghij")); n != 10 {
		t.Fatalf("second Write() = %d, want 10", n)
	}
	if got := buffer.Total(); got != 20 {
		t.Fatalf("Total() after two writes = %d, want 20", got)
	}
	if string(buffer.Bytes()) != "0123" {
		t.Fatalf("Bytes() = %q, want the first four bytes only", buffer.Bytes())
	}
}

func TestLimitedBufferUnderLimitIsNotTruncated(t *testing.T) {
	t.Parallel()

	buffer := NewLimitedBuffer(16)
	_, _ = buffer.Write([]byte("abc"))
	if buffer.Truncated() || buffer.Total() != 3 || string(buffer.Bytes()) != "abc" {
		t.Fatalf("buffer = truncated %v total %d bytes %q", buffer.Truncated(), buffer.Total(), buffer.Bytes())
	}
}

func TestEffectiveLimitFallsBackOnNonPositive(t *testing.T) {
	t.Parallel()

	if got := EffectiveLimit(0, 7); got != 7 {
		t.Fatalf("EffectiveLimit(0, 7) = %d, want 7", got)
	}
	if got := EffectiveLimit(-1, 7); got != 7 {
		t.Fatalf("EffectiveLimit(-1, 7) = %d, want 7", got)
	}
	if got := EffectiveLimit(3, 7); got != 3 {
		t.Fatalf("EffectiveLimit(3, 7) = %d, want 3", got)
	}
}
