// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	lockstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/lock"
	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// A derived scope belongs to a repository without carrying it in its partition
// key (#10054). The Go reachability scope's partition key is the planner's
// fairness key, shared by every repository of one scanner instance, so the only
// mapping is its scope id: this prefix followed by the repository id. Every
// selection below compares for equality on that built id. A prefix or LIKE match
// would reach repository:r_10 from repository:r_1, and the fairness key would
// erase every repository the instance scans.
const goReachabilityScopePrefix = pgshared.GoReachabilityScopePrefix

// Fragments shared by every statement that resolves a repository's scope set, so
// the fence, the purge, the capture, and the preview cannot disagree on it.
const (
	// derivedParentOpenRetirementQuery reads the parent repository's open
	// tombstone through the partial open-repo index. Any open row refuses,
	// complete included: only the repository's own commit may readmit it.
	derivedParentOpenRetirementQuery = `SELECT state FROM repository_retirements
		WHERE repo_id = $1 AND readmitted_at IS NULL LIMIT 1`
	// purgeDerivedFactCountQuery pre-counts the derived scope's facts for the
	// ledger, one prefix range of fact_records_scope_generation_idx. The scope
	// delete cascades them and reports nothing of its own.
	purgeDerivedFactCountQuery = `SELECT count(*) FROM fact_records WHERE scope_id = ANY($1)`
)

// Refused-commit outcomes on eshu_dp_repository_retirement_derived_commits_refused_total:
// a closed set. retiring is a scan racing an open retirement, which is expected
// and short. retired is a claim still landing after the purge, which keeps
// costing scanner work until the queue drains.
const (
	derivedCommitOutcomeRetiring = "retiring"
	derivedCommitOutcomeRetired  = "retired"
)

// derivedParentRepoID returns the repository id inside a derived scope id. It
// reports false for every other scope id, including the bare prefix.
func derivedParentRepoID(scopeID string) (string, bool) {
	repoID, ok := strings.CutPrefix(scopeID, goReachabilityScopePrefix)
	if !ok || repoID == "" {
		return "", false
	}
	return repoID, true
}

// retirementRepoKey names the repository a scope commit belongs to for retirement
// purposes: the parent for a derived scope, the partition key for any other.
func retirementRepoKey(scopeValue scope.IngestionScope) string {
	if parent, ok := derivedParentRepoID(scopeValue.ScopeID); ok {
		return parent
	}
	return scopeValue.PartitionKey
}

// acquireCommitSharedBarrier takes the commit's shared advisory barrier. A derived
// scope also takes its parent repository's key: its first scan's scope row is
// uncommitted, so the fence's row locks cannot see it, and only this key makes the
// fence wait until the row is visible and purgeable. The keys go in the sorted
// order the exclusive callers use, so a maintenance leader holding the parent and
// waiting for the fairness key cannot deadlock with this commit. Any other scope
// sends the one statement it always sent.
func acquireCommitSharedBarrier(ctx context.Context, tx db.ExecQueryer, scopeValue scope.IngestionScope) error {
	keys := []string{lockstore.DeferredMaintenanceRepoLockKey(scopeValue)}
	if parent, ok := derivedParentRepoID(scopeValue.ScopeID); ok {
		keys = lockstore.SortedUniqueRepoKeys(append(keys, parent))
	}
	for _, key := range keys {
		if err := lockstore.AcquireDeferredMaintenanceRepoSharedLock(ctx, tx, key); err != nil {
			return err
		}
	}
	return nil
}

// gateDerivedParent refuses a derived commit whose parent repository has an open
// tombstone. It runs after the shared barrier, under READ COMMITTED, so its fresh
// statement snapshot sees every marker committed before this commit took the
// parent key; a marker committed later finds the fence waiting behind this commit.
// It returns the refusal outcome, empty when the commit is admitted.
func gateDerivedParent(ctx context.Context, tx db.ExecQueryer, parent string) (string, error) {
	rows, err := tx.QueryContext(ctx, derivedParentOpenRetirementQuery, parent)
	if err != nil {
		return "", fmt.Errorf("read parent retirement: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("read parent retirement: %w", err)
		}
		return "", nil
	}
	var state string
	if err := rows.Scan(&state); err != nil {
		return "", fmt.Errorf("read parent retirement scan: %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("read parent retirement rows: %w", err)
	}
	if state == retirementstore.RetirementStateComplete {
		return derivedCommitOutcomeRetired, nil
	}
	return derivedCommitOutcomeRetiring, nil
}

// gateAndUpsertIngestionScope runs the retirement gates and writes the scope row.
// A derived scope's own partition key never names a tombstone, so its parent is
// gated first; every other scope goes straight to the folded gate.
func (s IngestionStore) gateAndUpsertIngestionScope(
	ctx context.Context,
	tx db.ExecQueryer,
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
) (ScopeGateOutcome, string, error) {
	if parent, ok := derivedParentRepoID(scopeValue.ScopeID); ok {
		outcome, err := gateDerivedParent(ctx, tx, parent)
		if err != nil {
			return ScopeGateRefusedRetiring, "", err
		}
		if outcome != "" {
			s.recordDerivedCommitRefused(ctx, outcome)
			if outcome == derivedCommitOutcomeRetired {
				return ScopeGateRefusedRetired, "", nil
			}
			return ScopeGateRefusedRetiring, "", nil
		}
	}
	return UpsertIngestionScope(ctx, tx, scopeValue, generation)
}

// recordDerivedCommitRefused counts one refused derived commit. The count lands
// before the rollback, and a failed rollback is the only way it overstates: that
// path already returns an error the claim retries. Nil instruments are a no-op.
func (s IngestionStore) recordDerivedCommitRefused(ctx context.Context, outcome string) {
	if s.Instruments == nil || s.Instruments.DerivedScopeCommitsRefused == nil {
		return
	}
	s.Instruments.DerivedScopeCommitsRefused.Add(ctx, 1,
		metric.WithAttributes(telemetry.AttrOutcome(outcome)))
}
