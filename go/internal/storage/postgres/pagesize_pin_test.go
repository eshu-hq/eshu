// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// TestListFactsByKindPageSizeMatchesFactBatchSize pins the pgshared page
// size (Wave 1A-0, #13538) to pgshared.FactBatchSize, the invariant the constant's
// original definition encoded by construction before the hoist.
func TestListFactsByKindPageSizeMatchesFactBatchSize(t *testing.T) {
	if pgshared.ListFactsByKindPageSize != pgshared.FactBatchSize {
		t.Fatalf("pgshared.ListFactsByKindPageSize = %d, want pgshared.FactBatchSize %d", pgshared.ListFactsByKindPageSize, pgshared.FactBatchSize)
	}
	if pgshared.ListFactsByKindPageSize != pgshared.FactBatchSize {
		t.Fatalf("pgshared.ListFactsByKindPageSize = %d, want pgshared.FactBatchSize %d", pgshared.ListFactsByKindPageSize, pgshared.FactBatchSize)
	}
}
