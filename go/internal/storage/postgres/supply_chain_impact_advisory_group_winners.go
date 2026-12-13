// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/advisory/group"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// advisoryGroupWinnerHiddenStatesSQL renders the shared hidden-suppression
// list for the winners reader. It is derived from
// supplychaincore.SupplyChainSuppressionHiddenStates (the evaluation.go:83-91
// source: not_affected, accepted_risk, false_positive, ignored,
// advisory_retracted) so a new hidden state hides here without a second edit;
// expired, provider_dismissed, and scope_mismatch stay visible by construction.
func advisoryGroupWinnerHiddenStatesSQL() string {
	hidden := supplychaincore.SupplyChainSuppressionHiddenStates()
	quoted := make([]string, 0, len(hidden))
	for _, state := range hidden {
		quoted = append(quoted, "'"+string(state)+"'")
	}
	return strings.Join(quoted, ",")
}

// advisoryGroupWinnerQualifyingStatusesSQL renders the qualifying impact set
// for the winners reader, derived from the impact-status vocabulary
// (impact_status.go): exact, derived, and possibly-affected findings project;
// known-fixed and unknown findings never do.
func advisoryGroupWinnerQualifyingStatusesSQL() string {
	qualifying := []supplychaincore.SupplyChainImpactStatus{
		supplychaincore.SupplyChainImpactAffectedExact,
		supplychaincore.SupplyChainImpactAffectedDerived,
		supplychaincore.SupplyChainImpactPossiblyAffected,
	}
	quoted := make([]string, 0, len(qualifying))
	for _, status := range qualifying {
		quoted = append(quoted, "'"+string(status)+"'")
	}
	return strings.Join(quoted, ",")
}

// advisoryGroupWinnerEffectiveStateSQL renders the expiry-aware effective
// suppression state over one winners row. It replicates the predicate shape of
// findings_queries.go:68-83 (supplyChainImpactEffectiveDecisionStateSQL) with
// the winners column type: suppression_expires_at is already a TIMESTAMPTZ, so
// the NULL branch covers "no expiry" and the text-validity pg_input_is_valid
// branch of the findings read has no typed-column equivalent; an expired
// suppression reads 'expired' and stays visible via the hidden-set filter.
func advisoryGroupWinnerEffectiveStateSQL() string {
	hidden := advisoryGroupWinnerHiddenStatesSQL()
	return `CASE
      WHEN w.suppression_state NOT IN (` + hidden + `)
        OR w.suppression_expires_at IS NULL
      THEN w.suppression_state
      WHEN w.suppression_expires_at <= NOW()
      THEN 'expired'
      ELSE w.suppression_state
    END`
}

// advisoryGroupWinnerPayloadSQL is the winner's finding payload: the supports row first, because the
// impact writer stores a finding only there since #10880 PR-C2, and the fact row only as the fallback for
// a winner whose support the backfill has not yet copied (the two carry the same payload). Both joins are
// primary-key lookups on the winner fact id. The fallback leaves with the fact_records join when the
// legacy readers go (#10880 PR-C2 m).
// #nosec G101 -- SQL COALESCE over row payload columns, not credentials; the name trips the hardcoded-credentials pattern.
const advisoryGroupWinnerPayloadSQL = "COALESCE(s.payload, f.payload)"

// advisoryGroupWinnersQuery selects the qualifying canonical winners behind
// one advisory group. The group matches on winners columns only (CVE when the
// row names one, else the advisory id), so the read never scans facts by CVE.
// Members and purl come only from the winner finding payload via winner_fact_id
// (supports.fact_id, falling back to fact_records.fact_id; the same join key the winners list read uses):
// members at the provenance.advisory_group_members path the impact writer
// emits (#10475; jsonb #> preserves the array bytes the scan decodes), and
// the protected-scan exclusion is the always-on subset of the static-winner
// predicate (finding_authority_sql.go:62-72): no scan association and no
// derived image scope. The classification EXISTS arm of that predicate is TRUE
// under non-protected reads, so it carries no rows here.
var advisoryGroupWinnersQuery = `SELECT w.repository_id,
       w.package_id,
       w.ecosystem,
       COALESCE(` + advisoryGroupWinnerPayloadSQL + `->>'purl', ''),
       w.cve_id,
       w.advisory_id,
       ` + advisoryGroupWinnerPayloadSQL + ` #> '{provenance,advisory_group_members}',
       w.subject_digest,
       w.workload_ids
FROM supply_chain_impact_canonical_winners AS w
LEFT JOIN supply_chain_impact_finding_supports AS s
  ON s.fact_id = w.winner_fact_id
LEFT JOIN fact_records AS f
  ON f.fact_id = w.winner_fact_id
WHERE (CASE WHEN btrim(w.cve_id) <> '' THEN w.cve_id ELSE w.advisory_id END) = $1
  AND w.impact_status IN (` + advisoryGroupWinnerQualifyingStatusesSQL() + `)
  AND ` + advisoryGroupWinnerEffectiveStateSQL() + ` NOT IN (` + advisoryGroupWinnerHiddenStatesSQL() + `)
  AND w.repository_id <> ''
  AND w.winner_scope_id NOT LIKE 'image://derived/%'
  AND NOT EXISTS (
        SELECT 1 FROM scanner_image_result_fact_associations AS finding_association
        WHERE finding_association.finding_fact_id = w.winner_fact_id
      )
ORDER BY w.repository_id, w.package_id`

// QualifyingAdvisoryGroupWinners returns the qualifying canonical winners
// behind one advisory group as advisorygroup.WinnerRow values, in
// repository/package order, with members and purl resolved from each winner's
// fact. A winner without a fact row still projects with an empty purl and nil
// members.
func (s FactStore) QualifyingAdvisoryGroupWinners(ctx context.Context, groupID string) ([]advisorygroup.WinnerRow, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	rows, err := s.database.QueryContext(ctx, advisoryGroupWinnersQuery, groupID)
	if err != nil {
		return nil, fmt.Errorf("qualifying advisory group winners: %w", err)
	}
	defer func() { _ = rows.Close() }()

	winners := make([]advisorygroup.WinnerRow, 0, 64)
	for rows.Next() {
		var row advisorygroup.WinnerRow
		var membersJSON, workloadsJSON []byte
		if err := rows.Scan(
			&row.RepositoryID,
			&row.PackageID,
			&row.Ecosystem,
			&row.PURL,
			&row.CVEID,
			&row.AdvisoryID,
			&membersJSON,
			&row.SubjectDigest,
			&workloadsJSON,
		); err != nil {
			return nil, fmt.Errorf("qualifying advisory group winners scan: %w", err)
		}
		if len(membersJSON) > 0 {
			var members []string
			if err := json.Unmarshal(membersJSON, &members); err != nil {
				return nil, fmt.Errorf("qualifying advisory group winners members: %w", err)
			}
			row.Members = members
		}
		if len(workloadsJSON) > 0 {
			var workloads []string
			if err := json.Unmarshal(workloadsJSON, &workloads); err != nil {
				return nil, fmt.Errorf("qualifying advisory group winners workload ids: %w", err)
			}
			row.WorkloadIDs = workloads
		}
		winners = append(winners, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("qualifying advisory group winners: %w", err)
	}
	return winners, nil
}

// AdvisoryGroupWinnersWatermark returns the winners maintainer's
// last-successful-rebuild timestamp from its singleton watermark row
// (supply_chain_impact_winners_materialization). The singleton is the
// freshness signal: the rebuild stamps it on every resweep even when no row
// changed, while a winner's materialized_at means "last content change" and
// would misreport freshness after a no-change resweep. Zero time with no error
// means the maintainer never populated the table.
func (s FactStore) AdvisoryGroupWinnersWatermark(ctx context.Context) (time.Time, error) {
	if s.database == nil {
		return time.Time{}, fmt.Errorf("fact store database is required")
	}
	rows, err := s.database.QueryContext(ctx, selectSupplyChainImpactWinnersWatermarkSQL)
	if err != nil {
		return time.Time{}, fmt.Errorf("advisory group winners watermark: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return time.Time{}, fmt.Errorf("advisory group winners watermark: %w", err)
		}
		return time.Time{}, nil
	}
	var at time.Time
	if err := rows.Scan(&at); err != nil {
		return time.Time{}, fmt.Errorf("advisory group winners watermark scan: %w", err)
	}
	if err := rows.Err(); err != nil {
		return time.Time{}, fmt.Errorf("advisory group winners watermark: %w", err)
	}
	return at, nil
}

var (
	_ advisorygroup.WinnersReader = FactStore{}
	_ advisorygroup.WinnersReader = (*FactStore)(nil)
)

// selectSupplyChainImpactWinnersFullSweepStateSQL reads the bounded full
// winners resweep singleton without writing a row (#12030). It is consulted
// only on the advisory_group_projection deferral path so fresh watermarks add
// zero SQL and an uninitialized table returns zero state.
const selectSupplyChainImpactWinnersFullSweepStateSQL = `SELECT s_start IS NOT NULL, full_id, batches_done, updated_at, last_full_completed_at
FROM supply_chain_impact_winners_full_sweep
WHERE singleton = 1`

// AdvisoryGroupWinnersFullSweepState returns the read-only snapshot of the
// bounded full winners resweep singleton (#12030). When the singleton row does
// not exist yet it returns a zero WinnersFullSweepState with nil error without
// inserting a row.
func (s FactStore) AdvisoryGroupWinnersFullSweepState(ctx context.Context) (advisorygroup.WinnersFullSweepState, error) {
	if s.database == nil {
		return advisorygroup.WinnersFullSweepState{}, fmt.Errorf("fact store database is required")
	}
	rows, err := s.database.QueryContext(ctx, selectSupplyChainImpactWinnersFullSweepStateSQL)
	if err != nil {
		return advisorygroup.WinnersFullSweepState{}, fmt.Errorf("advisory group winners full sweep state: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return advisorygroup.WinnersFullSweepState{}, fmt.Errorf("advisory group winners full sweep state: %w", err)
		}
		return advisorygroup.WinnersFullSweepState{}, nil
	}
	var (
		running             bool
		fullID, batchesDone sql.NullInt64
		updatedAt, lastDone sql.NullTime
	)
	if err := rows.Scan(&running, &fullID, &batchesDone, &updatedAt, &lastDone); err != nil {
		return advisorygroup.WinnersFullSweepState{}, fmt.Errorf("advisory group winners full sweep state scan: %w", err)
	}
	if err := rows.Err(); err != nil {
		return advisorygroup.WinnersFullSweepState{}, fmt.Errorf("advisory group winners full sweep state: %w", err)
	}
	state := advisorygroup.WinnersFullSweepState{
		Running:     running,
		FullID:      fullID.Int64,
		BatchesDone: batchesDone.Int64,
	}
	if updatedAt.Valid {
		state.UpdatedAt = updatedAt.Time.UTC()
	}
	if lastDone.Valid {
		state.LastFullCompletedAt = lastDone.Time.UTC()
	}
	return state, nil
}
