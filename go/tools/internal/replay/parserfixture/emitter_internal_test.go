// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserfixture

import (
	"strings"
	"testing"
)

func TestBoundedBufferCapsCapturedStderrAtLimit(t *testing.T) {
	t.Parallel()

	b := &boundedBuffer{max: maxSatelliteStderrBytes}
	chunkA := strings.Repeat("a", 3000)
	chunkB := strings.Repeat("b", 2000)
	chunkC := strings.Repeat("c", 500)

	for _, chunk := range []string{chunkA, chunkB, chunkC} {
		n, err := b.Write([]byte(chunk))
		if err != nil {
			t.Fatalf("Write(%d bytes): %v", len(chunk), err)
		}
		if n != len(chunk) {
			t.Fatalf("Write(%d bytes) returned n=%d, want %d", len(chunk), n, len(chunk))
		}
	}

	got := b.String()
	if len(got) != maxSatelliteStderrBytes {
		t.Fatalf("len(String()) = %d, want %d", len(got), maxSatelliteStderrBytes)
	}
	want := chunkA + strings.Repeat("b", maxSatelliteStderrBytes-len(chunkA))
	if got != want {
		t.Fatalf("boundedBuffer did not preserve exact %d-byte prefix", maxSatelliteStderrBytes)
	}
}
