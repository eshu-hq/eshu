// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltachain

import (
	"testing"

	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
)

func TestDeltaChainBaseMissingReturnsLayer0Error(t *testing.T) {
	t.Parallel()

	check := func(err *projectorcontract.DeltaBaseMissingError) {
		if err == nil || err.ScopeID != "scope-1" {
			t.Fatalf("BaseMissing() = %+v, want scope-1", err)
		}
	}
	check(BaseMissing("scope-1", "gen-1", Commits{}))
}
