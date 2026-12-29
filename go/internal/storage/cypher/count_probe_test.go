// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"errors"
	"fmt"
	"testing"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
)

// TestUnsupportedSentinelsMatchLayer0Contract pins the single source of
// truth: the cypher sentinels alias the contractwrite sentinels, so a guard
// wrapping one package's sentinel still matches with errors.Is from the
// other package. A duplicate errors.New with the same message would fail
// these assertions while keeping every message-based check green.
func TestUnsupportedSentinelsMatchLayer0Contract(t *testing.T) {
	t.Parallel()

	if !errors.Is(fmt.Errorf("wrapped: %w", ErrCountProbeUnsupported), contractwrite.ErrCountProbeUnsupported) {
		t.Fatal("cypher.ErrCountProbeUnsupported does not match contractwrite.ErrCountProbeUnsupported")
	}
	if !errors.Is(fmt.Errorf("wrapped: %w", contractwrite.ErrCountProbeUnsupported), ErrCountProbeUnsupported) {
		t.Fatal("contractwrite.ErrCountProbeUnsupported does not match cypher.ErrCountProbeUnsupported")
	}
	if !errors.Is(fmt.Errorf("wrapped: %w", ErrCountedWriteUnsupported), contractwrite.ErrCountedWriteUnsupported) {
		t.Fatal("cypher.ErrCountedWriteUnsupported does not match contractwrite.ErrCountedWriteUnsupported")
	}
	if !errors.Is(fmt.Errorf("wrapped: %w", contractwrite.ErrCountedWriteUnsupported), ErrCountedWriteUnsupported) {
		t.Fatal("contractwrite.ErrCountedWriteUnsupported does not match cypher.ErrCountedWriteUnsupported")
	}
}

// TestCountProbeIntValue pins the shared Bolt integer conversion both the
// projector and ingester executors use: one implementation, one behavior.
func TestCountProbeIntValue(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		in     any
		want   int64
		wantOK bool
	}{
		{"int64", int64(42), 42, true},
		{"int", int(42), 42, true},
		{"int32", int32(42), 42, true},
		{"float64", float64(42), 42, true},
		{"string", "42", 0, false},
		{"nil", nil, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got, ok := CountProbeIntValue(tc.in); got != tc.want || ok != tc.wantOK {
				t.Fatalf("CountProbeIntValue(%v) = (%d, %v), want (%d, %v)", tc.in, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}
