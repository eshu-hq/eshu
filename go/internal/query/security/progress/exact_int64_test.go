// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package progress

import "testing"

// TestUnmarshalFactPayloadPreservesExactInt64 proves a work-item fact
// payload integer above 2^53 decodes exactly, and that the empty-payload
// guard still errors instead of returning the exact decoder's nil map.
func TestUnmarshalFactPayloadPreservesExactInt64(t *testing.T) {
	t.Parallel()

	payload, err := unmarshalFactPayload([]byte(`{"exact_metric":9007199254740993}`))
	if err != nil {
		t.Fatalf("unmarshalFactPayload() error = %v", err)
	}
	if got, ok := payload["exact_metric"].(int64); !ok || got != 9007199254740993 {
		t.Fatalf("payload[exact_metric] = %T(%v), want int64(9007199254740993)", payload["exact_metric"], payload["exact_metric"])
	}
	if _, err := unmarshalFactPayload(nil); err == nil {
		t.Fatal("unmarshalFactPayload(nil) error = nil, want empty-payload error")
	}
}
