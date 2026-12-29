// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	scannercomponent "github.com/eshu-hq/eshu/go/internal/contract/scanner"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// GoEvidenceFencer retracts active go-reachability generations and reopens
// their supply-chain impact holders in one transaction (#10055, #11357).
// gomodules.Store implements this interface via FenceStaleGoEvidence.
type GoEvidenceFencer interface {
	FenceStaleGoEvidence(
		ctx context.Context,
		fences []scannercomponent.StaleEvidenceFence,
		observedAt time.Time,
	) (scannercomponent.StaleEvidenceFenceResult, error)
}

// goReachabilityScopePrefix is the derived go-reachability scope prefix,
// shared with the root ingestion gate through pgshared.
const goReachabilityScopePrefix = pgshared.GoReachabilityScopePrefix

const (
	// retirementScopesOfReposSQL selects the scopes of the repositories in the
	// text[] parameter $1, as ingestion_scopes AS s. The derived ids are built
	// once as an uncorrelated array so the row filter stays one comparison.
	retirementScopesOfReposSQL = `(s.partition_key = ANY($1) OR s.scope_id = ANY(ARRAY(
			SELECT '` + goReachabilityScopePrefix + `' || derived.repo_id FROM unnest($1::text[]) AS derived(repo_id))))`
	// retirementScopesOfRepoSQL is the single-repository form over text $1.
	retirementScopesOfRepoSQL = `(s.partition_key = $1 OR s.scope_id = '` + goReachabilityScopePrefix + `' || $1::text)`
	// retirementScopeRepoIDSQL names the repository a scope row of s belongs to,
	// so a budget breakdown charges a derived scope to its repository and never
	// to a fairness key no operator can act on.
	retirementScopeRepoIDSQL = `CASE WHEN starts_with(s.scope_id, '` + goReachabilityScopePrefix + `')
			THEN substr(s.scope_id, length('` + goReachabilityScopePrefix + `') + 1)
			ELSE s.partition_key END`
)

const (
	// purgeDerivedFactCountQuery pre-counts the derived scope's facts for the
	// ledger, one prefix range of fact_records_scope_generation_idx. The scope
	// delete cascades them and reports nothing of its own.
	purgeDerivedFactCountQuery = `SELECT count(*) FROM fact_records WHERE scope_id = ANY($1)`
)

// derivedScopesOf returns the locked scope ids that are this repository's derived
// scopes, by the exact id built from the repository.
func derivedScopesOf(repoID string, scopeIDs []string) []string {
	want := fmt.Sprintf("%s%s", goReachabilityScopePrefix, repoID)
	var derived []string
	for _, scopeID := range scopeIDs {
		if scopeID == want {
			derived = append(derived, scopeID)
		}
	}
	return derived
}

// addDerivedLedgerCounts names the repository's derived scopes and their facts in
// the deleted-row ledger and returns those scopes. The fact count is a pre-count:
// the scope delete cascades the facts and reports nothing of its own. A repository
// with no derived scope runs no statement and adds no entry.
func addDerivedLedgerCounts(
	ctx context.Context,
	tx db.Transaction,
	repoID string,
	scopeIDs []string,
	ledger map[string]int64,
) ([]string, error) {
	derived := derivedScopesOf(repoID, scopeIDs)
	if len(derived) == 0 {
		return nil, nil
	}
	factCount, err := pgshared.ScanSingleCount(ctx, tx, purgeDerivedFactCountQuery, derived)
	if err != nil {
		return nil, fmt.Errorf("retirement purge count derived facts: %w", err)
	}
	ledger["derived_ingestion_scopes"] = int64(len(derived))
	ledger["derived_fact_records"] = factCount
	return derived, nil
}

// recordDerivedScopesPurged counts the derived scopes a committed purge removed.
// Like the completion counter it lands after the commit, so a crash between the
// two under-counts rather than double-counts. Nil instruments are a no-op.
func recordDerivedScopesPurged(ctx context.Context, instruments *telemetry.Instruments, count int64) {
	if count == 0 || instruments == nil || instruments.DerivedScopesPurged == nil {
		return
	}
	instruments.DerivedScopesPurged.Add(ctx, count)
}

// recordRetirementPurged counts one completed operator retirement on
// eshu_dp_repository_retirements_purged_total (#7766). Nil instruments are
// a no-op. The count lands after the purge commit, so a crash between
// commit and emission under-counts rather than double-counts.
func recordRetirementPurged(ctx context.Context, instruments *telemetry.Instruments) {
	if instruments == nil || instruments.OperatorRepositoryRetirementsPurged == nil {
		return
	}
	instruments.OperatorRepositoryRetirementsPurged.Add(ctx, 1)
}

func canonicalGoScopeIDs(scopeIDs []string) []string {
	var goScopes []string
	for _, scopeID := range scopeIDs {
		if _, ok := scannercomponent.ParseGoReachabilityScopeID(scopeID); ok {
			goScopes = append(goScopes, scopeID)
		}
	}
	return goScopes
}

// listActiveGoEvidenceFences returns the active canonical go-reachability
// generations among scopeIDs, ordered by scope_id, so retirement fences each
// one and reopens its holders before nulling any scope pointer (#11357).
func listActiveGoEvidenceFences(
	ctx context.Context,
	queryer db.Queryer,
	scopeIDs []string,
) ([]scannercomponent.StaleEvidenceFence, error) {
	goScopes := canonicalGoScopeIDs(scopeIDs)
	if len(goScopes) == 0 {
		return nil, nil
	}
	rows, err := queryer.QueryContext(ctx, fenceActiveGoScopesForReposQuery, goScopes)
	if err != nil {
		return nil, fmt.Errorf("retirement fence read active go scopes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var fences []scannercomponent.StaleEvidenceFence
	for rows.Next() {
		var scopeID, generationID string
		if err := rows.Scan(&scopeID, &generationID); err != nil {
			return nil, fmt.Errorf("retirement fence scan active go scope: %w", err)
		}
		fences = append(fences, scannercomponent.StaleEvidenceFence{
			ScopeID:      scopeID,
			GenerationID: generationID,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("retirement fence iterate active go scopes: %w", err)
	}
	return fences, nil
}

// hasActiveGoEvidenceScopes reports whether any locked derived go-reachability
// scope still carries an active generation. Called inside fenceAcquire after
// locking ingestion_scopes so a successor Ack landing between the pre-tx Go
// fence and fenceAcquire triggers a clean restart instead of nulling an
// unfenced Go pointer (#11357).
func hasActiveGoEvidenceScopes(ctx context.Context, queryer db.Queryer, scopeIDs []string) (bool, error) {
	goScopes := canonicalGoScopeIDs(scopeIDs)
	if len(goScopes) == 0 {
		return false, nil
	}
	rows, err := queryer.QueryContext(ctx, fenceHasActiveGoScopesQuery, goScopes)
	if err != nil {
		return false, fmt.Errorf("retirement fence check active go scopes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var exists bool
	if rows.Next() {
		if err := rows.Scan(&exists); err != nil {
			return false, fmt.Errorf("retirement fence scan active go scopes: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("retirement fence iterate active go scopes check: %w", err)
	}
	return exists, nil
}

// fenceGoEvidenceBeforeAttempt runs the existing Go-modules fence for every
// active go-reachability scope in scopeIDs before fenceAttempt opens its
// transaction (#11357). Running in its own transaction preserves the global
// lock order (go-evidence advisory lock -> scope -> generation -> holders)
// without adding the go-evidence lock to the retirement transaction. A
// retryable lock error (55P03/40P01) requests a bounded restart; any other
// error (including SupportsNotReadyError) fails closed without retiring.
func (f RetirementFencer) fenceGoEvidenceBeforeAttempt(
	ctx context.Context,
	opts FenceOptions,
	repoIDs []string,
	scopeIDs []string,
) (scannercomponent.StaleEvidenceFenceResult, bool, error) {
	fences, err := listActiveGoEvidenceFences(ctx, f.queryer, scopeIDs)
	if err != nil {
		return scannercomponent.StaleEvidenceFenceResult{}, false, err
	}
	if len(fences) == 0 {
		return scannercomponent.StaleEvidenceFenceResult{}, false, nil
	}
	if f.GoEvidenceFencer == nil {
		opts.Logger.WarnContext(ctx, "repository retirement skipping go evidence fence: fencer not wired",
			slog.Any("repo_ids", repoIDs),
			slog.Int("active_go_scopes", len(fences)),
		)
		return scannercomponent.StaleEvidenceFenceResult{}, false, nil
	}
	result, err := f.GoEvidenceFencer.FenceStaleGoEvidence(ctx, fences, opts.Now().UTC())
	if err != nil {
		if isFenceRetryableLockError(err) {
			return result, true, nil
		}
		return result, false, fmt.Errorf("retirement fence go evidence: %w", err)
	}
	opts.Logger.InfoContext(ctx, "repository retirement fenced go evidence",
		slog.String("outcome", "fenced"),
		slog.Any("repo_ids", repoIDs),
		slog.Int("go_evidence_fenced", result.Fenced),
		slog.Int("go_holders_reopened", result.HoldersReopened),
	)
	return result, false, nil
}
