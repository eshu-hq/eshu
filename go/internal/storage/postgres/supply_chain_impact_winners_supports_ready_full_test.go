// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// TestResweepWinnersUnlessNewerStandsDownOnlyUnderANewerContract pins the
// supports-ready full's guard (#10880 PR-C1): under the resweep lock it re-reads
// the stored contract and, above this binary's version, runs nothing past that
// read, commits nothing and stamps no contract, reporting StoodDown. A current,
// lower, NULL or missing contract runs the full and stamps the binary's
// contract: unlike ResweepWinnersUnlessCurrent, a current contract does not stop
// it, because the supports-ready full rebuilds the current contract.
func TestResweepWinnersUnlessNewerStandsDownOnlyUnderANewerContract(t *testing.T) {
	t.Parallel()

	tx := &winnersFakeTx{
		claim: winnersClaimed(true), counts: &winnersCountRows{},
		storedContract: []any{sql.NullInt64{Int64: SupplyChainImpactWinnersContractVersion + 1, Valid: true}, sql.NullString{String: "newer", Valid: true}},
	}
	got, err := SupplyChainImpactWinnersStore{DB: &winnersFakeDB{tx: tx}}.ResweepWinnersUnlessNewer(context.Background())
	if err != nil || !got.Skipped || !got.StoodDown || got.ContractCurrent {
		t.Fatalf("newer stored contract: full = %+v, %v; want Skipped with StoodDown", got, err)
	}
	if want := []string{tryClaimSupplyChainImpactWinnersResweepSQL, selectSupplyChainImpactWinnersContractSQL}; !slices.Equal(tx.queries, want) {
		t.Fatalf("newer stored contract: queries = %q, want only the claim and the contract read", tx.queries)
	}
	if tx.committed || len(tx.contractStamps) != 0 {
		t.Fatalf("newer stored contract: committed %v, stamps %v; want nothing written", tx.committed, tx.contractStamps)
	}

	// A current, lower, NULL or missing contract never stops the guard, so
	// the supports-ready sweep runs (#11119 round-3 ruling decision 3); its
	// start re-reads full_needed under the lock
	// (TestStepWinnersFullSweepSupportsReadyStartsOnlyWhileFullNeeded) and the
	// live proofs drive its start, batch and final transactions.
	binary := SupplyChainImpactWinnersContractVersion
	for name, stored := range map[string]supplychaincore.SupplyChainImpactWinnersContract{
		"no row":  {BinaryVersion: binary},
		"null":    {Present: true, BinaryVersion: binary},
		"lower":   {Present: true, HasVersion: true, StoredVersion: binary - 1, BinaryVersion: binary},
		"current": {Present: true, HasVersion: true, StoredVersion: binary, BinaryVersion: binary},
	} {
		if stop, ok := winners.FullGuardStopsOn(winnersFullUnlessNewer, stored); ok {
			t.Fatalf("%s: guard stopped with %+v; want the full to run", name, stop)
		}
	}
}
