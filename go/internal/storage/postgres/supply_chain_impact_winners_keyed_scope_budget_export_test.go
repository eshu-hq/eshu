// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
)

// WinnersKeyedScopePlainIdentsSQLForTest is the shipped per-pair scope
// expansion SELECT over the supports plain identifier columns ($1 scope_id,
// $2 generation_id), for the #11836 T4 equivalence proof.
const WinnersKeyedScopePlainIdentsSQLForTest = winnersKeyedScopePairIdentsSelectSQL

// winnersIdentExprs renders the five identifier columns over the
// once-extracted record (#11120); the caller joins winnersDetoastFactLateral.
func winnersIdentExprs() string {
	return `COALESCE(d.package_id, ''),
       COALESCE(d.repository_id, ''),
       COALESCE(d.subject_digest, ''),
       COALESCE(NULLIF(d.cve_id, ''), NULLIF(d.advisory_id, ''), ''),
       COALESCE(d.advisory_id, '')`
}

// WinnersKeyedScopePayloadIdentsSQLForTest is the payload-identifier oracle
// over one pair: the identifier expressions and the guarded detoast lateral
// the single expansion CTAS ran, derived from the shipped helpers (never
// copied), over the same supports rows ($1 scope_id, $2 generation_id).
var WinnersKeyedScopePayloadIdentsSQLForTest = `SELECT fact.scope_id, fact.generation_id, ` + winnersIdentExprs() + `
FROM ` + winnersSupportsTable + ` AS fact` + winnersDetoastFactLateral + `
WHERE fact.scope_id = $1 AND fact.generation_id = $2`

// CollapseWinnersStagingForTest folds at most maxRows staged rows into the
// dirty log under the resweep lock and commits, so a live proof can read the
// seq and dirty_version a later tick must leave untouched.
func CollapseWinnersStagingForTest(ctx context.Context, database *sql.DB, maxRows int64) error {
	tx, err := (SQLDB{DB: database}).Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin collapse: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if claimed, err := claimSupplyChainImpactWinnersResweep(ctx, tx); err != nil || !claimed {
		return fmt.Errorf("claim resweep lock for collapse: claimed=%v err=%v", claimed, err)
	}
	if _, err := collapseWinnersStaging(ctx, tx, maxRows); err != nil {
		return err
	}
	return tx.Commit()
}
