// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payloadcore

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/contract/str"
)

func TestPayloadStrParity(t *testing.T) {
	t.Parallel()

	payload := map[string]any{"k": "  v  ", "n": nil}
	for _, key := range []string{"k", "n", "missing"} {
		if PayloadStr(payload, key) != str.PayloadStr(payload, key) {
			t.Fatalf("PayloadStr(%q) diverged from contract/str.PayloadStr", key)
		}
	}
}
