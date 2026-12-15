// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index_test

import (
	"context"
	"testing"

	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
)

// TestRetractLegacyVulnIntelRefusesWithoutDatabase is the fail-closed unit
// proof: with no database the sweep reports an error and touches nothing.
func TestRetractLegacyVulnIntelRefusesWithoutDatabase(t *testing.T) {
	t.Parallel()

	store := supplychainindex.NewStore(nil)
	res, err := store.RetractLegacyVulnIntelSupportsBatch(context.Background(), 10, 100)
	if err == nil {
		t.Fatal("RetractLegacyVulnIntelSupportsBatch(nil DB) succeeded, want database-required error")
	}
	if res.RowsDeleted != 0 || res.ScopesDrained != 0 || res.Complete {
		t.Fatalf("result = %+v, want zero result on fail-closed refusal", res)
	}
}
