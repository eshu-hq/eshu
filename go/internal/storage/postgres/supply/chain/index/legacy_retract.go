// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index

import (
	"context"
	"errors"
	"fmt"
)

// Bounded defaults for the quiescent vuln-intel:// legacy support retraction
// sweep (#11943 Stage 2B-3 PR1). One call drains at most
// defaultLegacyVulnIntelRetractScopes (scope, generation) pairs and at most
// defaultLegacyVulnIntelRetractRows support rows, so each call is one small
// WAL-paced step the maintenance loop paces and repeats until Complete.
const (
	defaultLegacyVulnIntelRetractScopes = 50
	defaultLegacyVulnIntelRetractRows   = 1000

	legacyVulnIntelScopeLower = "vuln-intel://"
	// legacyVulnIntelScopeUpper closes the btree range opened by
	// legacyVulnIntelScopeLower: ':' (0x3A) is the successor of '/'
	// (0x2F), so every scope_id with the vuln-intel:// prefix sorts inside
	// [lower, upper). The LIKE predicate re-checks the exact prefix.
	legacyVulnIntelScopeUpper = "vuln-intel::"

	maxLegacyVulnIntelRetractScopes = 200
	maxLegacyVulnIntelRetractRows   = 5000
)

const (
	// legacyVulnIntelSupportPairsSQL lists distinct (scope_id, generation_id)
	// pairs still holding vuln-intel:// supports. The range predicate on the
	// leading scope_id column drives the (scope_id, generation_id) btree
	// (supply_chain_impact_finding_supports_scope_generation_idx) as an index
	// range scan plus in-index group/sort, never a sequential scan; the LIKE
	// re-checks the exact prefix inside the range.
	legacyVulnIntelSupportPairsSQL = `
SELECT scope_id, generation_id
FROM supply_chain_impact_finding_supports
WHERE scope_id >= $1
  AND scope_id < $2
  AND scope_id LIKE 'vuln-intel://%'
GROUP BY scope_id, generation_id
ORDER BY scope_id ASC, generation_id ASC
LIMIT $3`

	legacyVulnIntelSupportsRemainSQL = `
SELECT EXISTS (
    SELECT 1
    FROM supply_chain_impact_finding_supports
    WHERE scope_id >= $1
      AND scope_id < $2
      AND scope_id LIKE 'vuln-intel://%'
)`

	// legacyVulnIntelSupportsRetractSQL deletes every support row of one
	// (scope, generation) pair and stages each distinct retracted winners key
	// through supply_chain_impact_winners_dirty_staging with source
	// 'fact_retract', exactly as the writer's replace-set retraction does
	// (writer_retract.go: retractedSupportsReturningSQL plus
	// retractedStagingSQL). The keyed winners tick then re-elects the active
	// image:/git-repository-scope: copy for the key, or retires an orphaned
	// EMPTY_OWNER winner when no live support remains — so the sweep never
	// orphans rows in supply_chain_impact_canonical_winners.
	legacyVulnIntelSupportsRetractSQL = `
WITH retracted AS (
    DELETE FROM supply_chain_impact_finding_supports
    WHERE scope_id = $1
      AND generation_id = $2
    RETURNING
        package_id,
        repository_id,
        subject_digest,
        COALESCE(NULLIF(cve_id, ''), NULLIF(advisory_id, ''), '') AS c0,
        advisory_id,
        cve_id,
        COALESCE(payload #>> '{provenance,advisory_group_members}', '[]') AS members
),
ordered AS (
    SELECT DISTINCT package_id, repository_id, subject_digest, c0, advisory_id
    FROM retracted
    ORDER BY package_id, repository_id, subject_digest, c0, advisory_id
),
upserted AS (
    INSERT INTO supply_chain_impact_winners_dirty_staging
        (kind, source, package_id, repository_id, subject_digest, c0, advisory_id, shard_id)
    SELECT 'fact', 'fact_retract', package_id, repository_id, subject_digest, c0, advisory_id,
           eshu_supply_chain_impact_winners_shard(package_id, repository_id, subject_digest, c0, advisory_id)
    FROM ordered
    RETURNING 1
)
SELECT (SELECT count(*) FROM retracted) AS deleted,
       (SELECT count(*) FROM upserted) AS marked`
)

// ErrLegacyVulnIntelRetractNotReady is returned when the retraction sweep is
// asked to run before the Stage 2B-1 cutover converged. The sweep is
// fail-closed: legacy supports are the pre-cutover fallback, and deleting
// them while asset-owned evaluation is not ready would drop findings no pass
// re-derives.
var ErrLegacyVulnIntelRetractNotReady = errors.New("legacy vuln-intel support retraction refused: cutover not ready")

// RetractLegacyVulnIntelResult summarizes one bounded retraction step.
type RetractLegacyVulnIntelResult struct {
	// ScopesDrained counts the (scope_id, generation_id) pairs fully drained.
	ScopesDrained int64
	// RowsDeleted counts the support rows deleted.
	RowsDeleted int64
	// KeysMarked counts the distinct winners keys staged for the keyed
	// resweep (source 'fact_retract').
	KeysMarked int64
	// Complete is true when no vuln-intel:// support row remains.
	Complete bool
}

// RetractLegacyVulnIntelSupportsBatch deletes a bounded batch of remaining
// active supply_chain_impact_finding_supports rows whose scope_id carries the
// vuln-intel:// prefix (quiescent legacy scopes, including the empty-owner
// Alpine batch rows), staging each retracted winners key for the keyed
// resweep so supply_chain_impact_canonical_winners converges without orphans.
//
// The sweep is idempotent (a re-run with zero rows left deletes nothing and
// reports Complete) and fail-closed (it refuses with
// ErrLegacyVulnIntelRetractNotReady unless IsCutoverReady is true). Non-positive
// limits select the defaults; limits above the maxima clamp to them.
func (s Store) RetractLegacyVulnIntelSupportsBatch(ctx context.Context, scopeLimit, rowLimit int) (RetractLegacyVulnIntelResult, error) {
	var res RetractLegacyVulnIntelResult
	if s.DB == nil {
		return res, errors.New("catalog/asset index store database is required")
	}
	ready, err := s.IsCutoverReady(ctx)
	if err != nil {
		return res, fmt.Errorf("check cutover readiness for legacy vuln-intel retraction: %w", err)
	}
	if !ready {
		return res, ErrLegacyVulnIntelRetractNotReady
	}
	if scopeLimit <= 0 {
		scopeLimit = defaultLegacyVulnIntelRetractScopes
	}
	if rowLimit <= 0 {
		rowLimit = defaultLegacyVulnIntelRetractRows
	}
	if scopeLimit > maxLegacyVulnIntelRetractScopes {
		scopeLimit = maxLegacyVulnIntelRetractScopes
	}
	if rowLimit > maxLegacyVulnIntelRetractRows {
		rowLimit = maxLegacyVulnIntelRetractRows
	}
	pairs, err := s.listLegacyVulnIntelSupportPairs(ctx, scopeLimit)
	if err != nil {
		return res, err
	}
	for _, p := range pairs {
		deleted, marked, err := s.retractLegacyVulnIntelSupportPair(ctx, p.scopeID, p.generationID)
		if err != nil {
			return res, err
		}
		res.ScopesDrained++
		res.RowsDeleted += deleted
		res.KeysMarked += marked
		if res.RowsDeleted >= int64(rowLimit) {
			break
		}
	}
	remain, err := s.legacyVulnIntelSupportsRemain(ctx)
	if err != nil {
		return res, err
	}
	res.Complete = !remain
	return res, nil
}

type legacyVulnIntelSupportPair struct {
	scopeID      string
	generationID string
}

func (s Store) listLegacyVulnIntelSupportPairs(ctx context.Context, limit int) ([]legacyVulnIntelSupportPair, error) {
	rows, err := s.DB.QueryContext(ctx, legacyVulnIntelSupportPairsSQL, legacyVulnIntelScopeLower, legacyVulnIntelScopeUpper, limit)
	if err != nil {
		return nil, fmt.Errorf("list legacy vuln-intel support pairs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []legacyVulnIntelSupportPair
	for rows.Next() {
		var p legacyVulnIntelSupportPair
		if err := rows.Scan(&p.scopeID, &p.generationID); err != nil {
			return nil, fmt.Errorf("scan legacy vuln-intel support pair: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate legacy vuln-intel support pairs: %w", err)
	}
	return out, nil
}

func (s Store) legacyVulnIntelSupportsRemain(ctx context.Context) (bool, error) {
	rows, err := s.DB.QueryContext(ctx, legacyVulnIntelSupportsRemainSQL, legacyVulnIntelScopeLower, legacyVulnIntelScopeUpper)
	if err != nil {
		return false, fmt.Errorf("probe remaining legacy vuln-intel supports: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var remain bool
	if rows.Next() {
		if err := rows.Scan(&remain); err != nil {
			return false, fmt.Errorf("scan remaining legacy vuln-intel supports: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("probe remaining legacy vuln-intel supports: %w", err)
	}
	return remain, nil
}

func (s Store) retractLegacyVulnIntelSupportPair(ctx context.Context, scopeID, generationID string) (deleted, marked int64, err error) {
	rows, err := s.DB.QueryContext(ctx, legacyVulnIntelSupportsRetractSQL, scopeID, generationID)
	if err != nil {
		return 0, 0, fmt.Errorf("retract legacy vuln-intel supports for %s/%s: %w", scopeID, generationID, err)
	}
	defer func() { _ = rows.Close() }()
	found := false
	for rows.Next() {
		if err := rows.Scan(&deleted, &marked); err != nil {
			return 0, 0, fmt.Errorf("read legacy vuln-intel retraction counts: %w", err)
		}
		found = true
	}
	if err := rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("read legacy vuln-intel retraction counts: %w", err)
	}
	if !found {
		return 0, 0, fmt.Errorf("retract legacy vuln-intel supports for %s/%s: no count row", scopeID, generationID)
	}
	return deleted, marked, nil
}
