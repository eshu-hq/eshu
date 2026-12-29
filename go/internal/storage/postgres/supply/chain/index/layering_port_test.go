// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/contract/str"
)

func TestSupplyChainIndexUsesLayer0StrContract(t *testing.T) {
	t.Parallel()

	if got := str.PayloadStr(map[string]any{"digest": " sha256:abc "}, "digest"); got != "sha256:abc" {
		t.Fatalf("PayloadStr() = %q, want sha256:abc", got)
	}
}
