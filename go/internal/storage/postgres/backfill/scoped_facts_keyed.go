// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// RelationshipReferenceCandidateKeyBackfillMarker identifies the completed
// version-2 backfill marker for relationship_reference_candidate_keys (#12019).
// Only once this marker is stamped does LoadAnchorScopedRelationshipFactsBudget
// activate the two-query keyed um_* cutover; until then the single legacy
// LIKE ANY query runs verbatim.
const RelationshipReferenceCandidateKeyBackfillMarker = "relationship_reference_candidate_keys_v2"

// RelationshipReferenceCandidateKeysReadySQL probes whether the version-2
// relationship_reference_candidate_keys backfill ready marker is present.
// Exported so FIFO unit-test fakes can intercept it without consuming scripted
// page responses.
const RelationshipReferenceCandidateKeysReadySQL = `
SELECT EXISTS (
    SELECT 1 FROM relationship_reference_candidate_keys_backfill_markers WHERE marker_name = $1
)
`

const markRelationshipReferenceCandidateKeysReadySQL = `
INSERT INTO relationship_reference_candidate_keys_backfill_markers (marker_name)
VALUES ($1)
ON CONFLICT (marker_name) DO NOTHING
`

const revokeRelationshipReferenceCandidateKeysReadySQL = `
DELETE FROM relationship_reference_candidate_keys_backfill_markers
WHERE marker_name = $1
`

// RelationshipReferenceCandidateKeysReady reports whether the keyed um_*
// cutover may run for anchor-scoped relationship fact loads (#12019).
func RelationshipReferenceCandidateKeysReady(ctx context.Context, queryer db.Queryer) (bool, error) {
	if queryer == nil {
		return false, nil
	}
	rows, err := queryer.QueryContext(ctx, RelationshipReferenceCandidateKeysReadySQL, RelationshipReferenceCandidateKeyBackfillMarker)
	if err != nil {
		return false, fmt.Errorf("check relationship reference candidate keys readiness: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, rows.Err()
	}
	var ready bool
	if err := rows.Scan(&ready); err != nil {
		return false, fmt.Errorf("scan relationship reference candidate keys readiness: %w", err)
	}
	return ready, rows.Err()
}

// MarkRelationshipReferenceCandidateKeysReady stamps the version-2 backfill
// completion marker idempotently (#12019). Call only after Pass 1 = 0 pre-v2
// rows, Pass 2 = 0 missing active rows, and Pass 3 = 0 verified orphans.
func MarkRelationshipReferenceCandidateKeysReady(ctx context.Context, database db.ExecQueryer) error {
	if database == nil {
		return fmt.Errorf("mark relationship reference candidate keys ready: nil database")
	}
	if _, err := database.ExecContext(ctx, markRelationshipReferenceCandidateKeysReadySQL, RelationshipReferenceCandidateKeyBackfillMarker); err != nil {
		return fmt.Errorf("mark relationship reference candidate keys ready: %w", err)
	}
	return nil
}

// RevokeRelationshipReferenceCandidateKeysReady deletes the version-2 backfill
// completion marker idempotently so readers immediately fail closed to the
// legacy query whenever post-ready pre-v2 (keys_version < 2) residue is detected (#12019).
func RevokeRelationshipReferenceCandidateKeysReady(ctx context.Context, database db.ExecQueryer) error {
	if database == nil {
		return fmt.Errorf("revoke relationship reference candidate keys ready: nil database")
	}
	if _, err := database.ExecContext(ctx, revokeRelationshipReferenceCandidateKeysReadySQL, RelationshipReferenceCandidateKeyBackfillMarker); err != nil {
		return fmt.Errorf("revoke relationship reference candidate keys ready: %w", err)
	}
	return nil
}

// probeRelationshipReferenceCandidateKeysReady checks the ready marker once
// per LoadAnchorScopedRelationshipFactsBudget call, failing open to the legacy
// query on probe errors with a structured log line.
func probeRelationshipReferenceCandidateKeysReady(ctx context.Context, queryer db.Queryer) bool {
	if queryer == nil {
		return false
	}
	ready, err := RelationshipReferenceCandidateKeysReady(ctx, queryer)
	if err != nil {
		log.Printf("event_name=relationship_reference_candidate_keys.readiness_probe_failed error=%q", err.Error())
		return false
	}
	return ready
}

// keyedUnconditionalMarkerRelationshipFactSelectBody is Query A of the #12019
// two-query keyed cutover. It drives exclusively from the partial covering
// btree relationship_reference_candidate_keys_unconditional_markers_idx
// (migration 421), filters active/latest generations via ingestion_scopes +
// LATERAL scope_generations BEFORE probing fact_records_pkey, and carries NO
// $1 array parameter.
const keyedUnconditionalMarkerRelationshipFactSelectBody = `WITH active_marker_candidates AS MATERIALIZED (
    SELECT
        ref.fact_id,
        ref.scope_id,
        ref.generation_id
    FROM relationship_reference_candidate_keys AS ref
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = ref.scope_id
    JOIN LATERAL (
        SELECT generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = scope.scope_id
        ORDER BY generation.ingested_at DESC, generation.generation_id DESC
        LIMIT 1
    ) AS latest_gen ON TRUE
    WHERE ref.keys_version >= 2
      AND (
        ref.um_kind_application
        OR ref.um_artifact_argocd
        OR ref.um_argocd_applications
        OR ref.um_argocd_applicationsets
        OR ref.um_flux_git_repositories
      )
      AND COALESCE(scope.active_generation_id, latest_gen.generation_id) = ref.generation_id
)
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM active_marker_candidates AS candidate
JOIN LATERAL (
    SELECT f.*
    FROM fact_records AS f
    WHERE f.fact_id = candidate.fact_id
    LIMIT 1
) AS fact ON TRUE
WHERE fact.scope_id = candidate.scope_id
  AND fact.generation_id = candidate.generation_id
  AND fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
  AND fact.is_tombstone = FALSE`

// ListKeyedUnconditionalMarkerRelationshipFactRecordsQuery is the unpaged
// Query A form for differential verification (#12019).
const ListKeyedUnconditionalMarkerRelationshipFactRecordsQuery = keyedUnconditionalMarkerRelationshipFactSelectBody + `
ORDER BY fact.observed_at ASC, fact.fact_id ASC
`

// ListKeyedUnconditionalMarkerRelationshipFactRecordsFirstPageQuery is the
// first keyset page of Query A (#12019, #6154).
const ListKeyedUnconditionalMarkerRelationshipFactRecordsFirstPageQuery = keyedUnconditionalMarkerRelationshipFactSelectBody + `
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $1
`

// ListKeyedUnconditionalMarkerRelationshipFactRecordsCursorPageQuery is the
// follow-on keyset page of Query A (#12019, #6154).
const ListKeyedUnconditionalMarkerRelationshipFactRecordsCursorPageQuery = keyedUnconditionalMarkerRelationshipFactSelectBody + `
  AND ((fact.observed_at, fact.fact_id) > ($1, $2))
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $3
`

// loadAnchorScopedRelationshipFactsKeyedBudget executes the #12019 two-query
// keyed cutover: Query A (keyed um_* arm via partial index, no LIKE array) +
// Query B (CatalogPayloadAnchors-only arm via fact_records_anchor_payload_trgm_idx).
// It deduplicates by FactID, charges RelationshipFactLoadBudget.MaxBytes once
// per unique FactID retained (failing loudly on budget breach), and sorts the
// merged envelopes deterministically by (ObservedAt ASC, FactID ASC).
func loadAnchorScopedRelationshipFactsKeyedBudget(
	ctx context.Context,
	queryer db.Queryer,
	catalogAnchors []string,
	budget RelationshipFactLoadBudget,
	pageSize int,
) ([]facts.Envelope, RelationshipFactLoadStats, error) {
	if queryer == nil || len(catalogAnchors) == 0 {
		return nil, RelationshipFactLoadStats{}, nil
	}
	if pageSize <= 0 {
		pageSize = backfillFactPageSize
	}
	appName := backfillApplicationName(ctx, BackfillApplicationNamePerCommit)

	seen := make(map[string]struct{})
	var merged []facts.Envelope
	var stats RelationshipFactLoadStats

	// Query A: keyed unconditional-marker arm (um_*).
	if err := pageKeyedUnconditionalMarkerFacts(
		ctx, queryer, appName, pageSize, budget, seen, &merged, &stats,
	); err != nil {
		return nil, stats, err
	}

	// Query B: catalog-anchor-only LIKE ANY arm (omits UnconditionalPayloadMarkers).
	likeTerms := buildPayloadAnchorLikeTerms(catalogAnchors)
	if len(likeTerms) > 0 {
		if err := pageCatalogAnchorFactsDedup(
			ctx, queryer, appName, likeTerms, pageSize, budget, seen, &merged, &stats,
		); err != nil {
			return nil, stats, err
		}
	}

	if len(merged) == 0 {
		return nil, stats, nil
	}
	sort.Slice(merged, func(i, j int) bool {
		if !merged[i].ObservedAt.Equal(merged[j].ObservedAt) {
			return merged[i].ObservedAt.Before(merged[j].ObservedAt)
		}
		return merged[i].FactID < merged[j].FactID
	})
	return merged, stats, nil
}

func pageKeyedUnconditionalMarkerFacts(
	ctx context.Context,
	queryer db.Queryer,
	appName string,
	pageSize int,
	budget RelationshipFactLoadBudget,
	seen map[string]struct{},
	merged *[]facts.Envelope,
	stats *RelationshipFactLoadStats,
) error {
	var cursorSet bool
	var cursorAt time.Time
	var cursorID string
	for {
		query, args := keyedUnconditionalMarkerPageQuery(pageSize, cursorSet, cursorAt, cursorID)
		var pageCount int
		var lastAt time.Time
		var lastID string
		pageErr := runGuardedBackfillQuery(
			ctx, queryer, anchorScopedStatementTimeout, appName,
			func(q db.Queryer) error {
				rows, err := q.QueryContext(ctx, query, args...)
				if err != nil {
					return err
				}
				defer func() { _ = rows.Close() }()
				for rows.Next() {
					envelope, size, scanErr := ScanFactEnvelopeWithPayloadSize(rows)
					if scanErr != nil {
						return scanErr
					}
					pageCount++
					lastAt, lastID = envelope.ObservedAt, envelope.FactID
					if envelope.FactID != "" {
						if _, dup := seen[envelope.FactID]; dup {
							continue
						}
						seen[envelope.FactID] = struct{}{}
					}
					stats.Rows++
					stats.Bytes += int64(size)
					if budget.MaxBytes > 0 && stats.Bytes > budget.MaxBytes {
						return ErrRelationshipFactLoadBudgetExceeded
					}
					*merged = append(*merged, envelope)
				}
				return rows.Err()
			},
		)
		if pageErr != nil {
			return classifyAnchorScopedPageError(ctx, pageErr)
		}
		if pageCount < pageSize {
			return nil
		}
		cursorAt, cursorID, cursorSet = lastAt, lastID, true
	}
}

func pageCatalogAnchorFactsDedup(
	ctx context.Context,
	queryer db.Queryer,
	appName string,
	likeTerms []string,
	pageSize int,
	budget RelationshipFactLoadBudget,
	seen map[string]struct{},
	merged *[]facts.Envelope,
	stats *RelationshipFactLoadStats,
) error {
	var cursorSet bool
	var cursorAt time.Time
	var cursorID string
	for {
		query, args := anchorScopedPageQuery(likeTerms, pageSize, cursorSet, cursorAt, cursorID)
		var pageCount int
		var lastAt time.Time
		var lastID string
		pageErr := runGuardedBackfillQuery(
			ctx, queryer, anchorScopedStatementTimeout, appName,
			func(q db.Queryer) error {
				rows, err := q.QueryContext(ctx, query, args...)
				if err != nil {
					return err
				}
				defer func() { _ = rows.Close() }()
				for rows.Next() {
					envelope, size, scanErr := ScanFactEnvelopeWithPayloadSize(rows)
					if scanErr != nil {
						return scanErr
					}
					pageCount++
					lastAt, lastID = envelope.ObservedAt, envelope.FactID
					if envelope.FactID != "" {
						if _, dup := seen[envelope.FactID]; dup {
							continue
						}
						seen[envelope.FactID] = struct{}{}
					}
					stats.Rows++
					stats.Bytes += int64(size)
					if budget.MaxBytes > 0 && stats.Bytes > budget.MaxBytes {
						return ErrRelationshipFactLoadBudgetExceeded
					}
					*merged = append(*merged, envelope)
				}
				return rows.Err()
			},
		)
		if pageErr != nil {
			return classifyAnchorScopedPageError(ctx, pageErr)
		}
		if pageCount < pageSize {
			return nil
		}
		cursorAt, cursorID, cursorSet = lastAt, lastID, true
	}
}

func keyedUnconditionalMarkerPageQuery(
	pageSize int, cursorSet bool, cursorAt time.Time, cursorID string,
) (string, []any) {
	if !cursorSet {
		return ListKeyedUnconditionalMarkerRelationshipFactRecordsFirstPageQuery, []any{pageSize}
	}
	return ListKeyedUnconditionalMarkerRelationshipFactRecordsCursorPageQuery, []any{cursorAt, cursorID, pageSize}
}

func classifyAnchorScopedPageError(ctx context.Context, pageErr error) error {
	if errors.Is(pageErr, ErrRelationshipFactLoadBudgetExceeded) {
		return pageErr
	}
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return backfillTimeoutExceeded(
				"anchor-scoped relationship fact load", anchorScopedOverallTimeout, pageErr,
			)
		}
		return pageErr
	}
	if isBackfillTimeoutError(pageErr) {
		return backfillTimeoutExceeded(
			"anchor-scoped relationship fact load", anchorScopedStatementTimeout, pageErr,
		)
	}
	return pageErr
}
