// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// TestListFactsByKindPageSizeMatchesFactBatchSize pins the pgshared page
// size (Wave 1A-0, #13538) to factBatchSize, the invariant the constant's
// original definition encoded by construction before the hoist.
func TestListFactsByKindPageSizeMatchesFactBatchSize(t *testing.T) {
	if listFactsByKindPageSize != factBatchSize {
		t.Fatalf("listFactsByKindPageSize = %d, want factBatchSize %d", listFactsByKindPageSize, factBatchSize)
	}
	if pgshared.ListFactsByKindPageSize != factBatchSize {
		t.Fatalf("pgshared.ListFactsByKindPageSize = %d, want factBatchSize %d", pgshared.ListFactsByKindPageSize, factBatchSize)
	}
}
