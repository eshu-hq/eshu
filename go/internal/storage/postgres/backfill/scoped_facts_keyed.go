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
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// RelationshipReferenceCandidateKeyV2BackfillMarker identifies the completed
// version-2 backfill marker for Query A keyed um_* cutover (#12019). While v3
// backfills, v2 keeps Query A keyed and Query B on the legacy LIKE ANY arm.
const RelationshipReferenceCandidateKeyV2BackfillMarker = "relationship_reference_candidate_keys_v2"

// RelationshipReferenceCandidateKeyBackfillMarker identifies the completed
// version-3 backfill marker for relationship_reference_candidate_keys (#12533).
// Once stamped, LoadAnchorScopedRelationshipFactsBudget activates both Query A
// (keyed um_*) and Query B (keyed reference_tokens && $1::text[]).
const RelationshipReferenceCandidateKeyBackfillMarker = "relationship_reference_candidate_keys_v3"

// RelationshipReferenceCandidateKeysReadySQL probes whether a
// relationship_reference_candidate_keys backfill ready marker ($1) is present.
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
   OR (marker_name = $2 AND EXISTS (
       SELECT 1 FROM relationship_reference_candidate_keys WHERE keys_version < 2
   ))
`

// RelationshipReferenceCandidateKeysReady reports whether the current keyed
// cutover marker (v3) is stamped (#12019, #12533).
func RelationshipReferenceCandidateKeysReady(ctx context.Context, queryer db.Queryer) (bool, error) {
	return relationshipReferenceCandidateKeysMarkerReady(ctx, queryer, RelationshipReferenceCandidateKeyBackfillMarker)
}

func relationshipReferenceCandidateKeysMarkerReady(ctx context.Context, queryer db.Queryer, marker string) (bool, error) {
	if queryer == nil {
		return false, nil
	}
	rows, err := queryer.QueryContext(ctx, RelationshipReferenceCandidateKeysReadySQL, marker)
	if err != nil {
		return false, fmt.Errorf("check relationship reference candidate keys readiness (%s): %w", marker, err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, rows.Err()
	}
	var ready bool
	if err := rows.Scan(&ready); err != nil {
		return false, fmt.Errorf("scan relationship reference candidate keys readiness (%s): %w", marker, err)
	}
	return ready, rows.Err()
}

// MarkRelationshipReferenceCandidateKeysReady stamps the version-3 backfill
// completion marker idempotently (#12019, #12533). Call only after Pass 1 = 0
// pre-v3 rows, Pass 2 = 0 missing active rows, and Pass 3 = 0 verified orphans.
func MarkRelationshipReferenceCandidateKeysReady(ctx context.Context, database db.ExecQueryer) error {
	if database == nil {
		return fmt.Errorf("mark relationship reference candidate keys ready: nil database")
	}
	if _, err := database.ExecContext(ctx, markRelationshipReferenceCandidateKeysReadySQL, RelationshipReferenceCandidateKeyBackfillMarker); err != nil {
		return fmt.Errorf("mark relationship reference candidate keys ready: %w", err)
	}
	return nil
}

// RevokeRelationshipReferenceCandidateKeysReady deletes the version-3 backfill
// completion marker idempotently whenever post-ready pre-v3 (keys_version < 3)
// residue is detected, and also revokes the version-2 marker when pre-v2
// (keys_version < 2) rows exist so readers fail closed to legacy SQL (#12533).
func RevokeRelationshipReferenceCandidateKeysReady(ctx context.Context, database db.ExecQueryer) error {
	if database == nil {
		return fmt.Errorf("revoke relationship reference candidate keys ready: nil database")
	}
	if _, err := database.ExecContext(
		ctx,
		revokeRelationshipReferenceCandidateKeysReadySQL,
		RelationshipReferenceCandidateKeyBackfillMarker,
		RelationshipReferenceCandidateKeyV2BackfillMarker,
	); err != nil {
		return fmt.Errorf("revoke relationship reference candidate keys ready: %w", err)
	}
	return nil
}

type relationshipReferenceCutoverTier uint8

const (
	relationshipReferenceCutoverLegacy relationshipReferenceCutoverTier = iota
	relationshipReferenceCutoverV2Markers
	relationshipReferenceCutoverV3Tokens
)

// probeRelationshipReferenceCandidateKeysTier checks readiness markers once per
// LoadAnchorScopedRelationshipFactsBudget call: v3 enables keyed Query A + keyed
// exact-token Query B; v2 keeps keyed Query A + legacy LIKE ANY Query B during
// rolling v3 backfill; any probe error fails open to legacy with a structured log.
func probeRelationshipReferenceCandidateKeysTier(ctx context.Context, queryer db.Queryer) relationshipReferenceCutoverTier {
	if queryer == nil {
		return relationshipReferenceCutoverLegacy
	}
	v3Ready, err := relationshipReferenceCandidateKeysMarkerReady(ctx, queryer, RelationshipReferenceCandidateKeyBackfillMarker)
	if err != nil {
		log.Printf("event_name=relationship_reference_candidate_keys.readiness_probe_failed error=%q", err.Error())
		return relationshipReferenceCutoverLegacy
	}
	if v3Ready {
		return relationshipReferenceCutoverV3Tokens
	}
	v2Ready, err := relationshipReferenceCandidateKeysMarkerReady(ctx, queryer, RelationshipReferenceCandidateKeyV2BackfillMarker)
	if err != nil {
		log.Printf("event_name=relationship_reference_candidate_keys.readiness_probe_failed error=%q", err.Error())
		return relationshipReferenceCutoverLegacy
	}
	if v2Ready {
		return relationshipReferenceCutoverV2Markers
	}
	return relationshipReferenceCutoverLegacy
}

const keyedCandidateFactProjection = `SELECT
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
FROM `

const keyedCandidateFactRecordsJoinTail = ` AS candidate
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

// keyedUnconditionalMarkerRelationshipFactSelectBody is Query A of the #12019
// two-query keyed cutover. It drives exclusively from the partial covering
// btree relationship_reference_candidate_keys_unconditional_markers_idx
// (migration 423), filters active/latest generations via ingestion_scopes +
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
` + keyedCandidateFactProjection + `active_marker_candidates` + keyedCandidateFactRecordsJoinTail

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

// keyedCatalogAnchorRelationshipFactSelectBody is Query B of the #12533 keyed
// v3 cutover. It drives from the partial GIN index
// relationship_reference_candidate_keys_tokens_gin_idx (migration 491) via
// exact token array overlap (reference_tokens && $1::text[]), filters active
// generations before probing fact_records_pkey, and eliminates trigram false
// positives from the retired fact_records_anchor_payload_trgm_idx (#12920).
const keyedCatalogAnchorRelationshipFactSelectBody = `WITH active_anchor_candidates AS MATERIALIZED (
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
    WHERE ref.keys_version >= 3
      AND ref.reference_tokens && $1::text[]
      AND COALESCE(scope.active_generation_id, latest_gen.generation_id) = ref.generation_id
)
` + keyedCandidateFactProjection + `active_anchor_candidates` + keyedCandidateFactRecordsJoinTail

// ListKeyedCatalogAnchorRelationshipFactRecordsQuery is the unpaged keyed
// Query B form for differential verification (#12533).
const ListKeyedCatalogAnchorRelationshipFactRecordsQuery = keyedCatalogAnchorRelationshipFactSelectBody + `
ORDER BY fact.observed_at ASC, fact.fact_id ASC
`

// ListKeyedCatalogAnchorRelationshipFactRecordsFirstPageQuery is the first
// keyset page of keyed Query B (#12533).
const ListKeyedCatalogAnchorRelationshipFactRecordsFirstPageQuery = keyedCatalogAnchorRelationshipFactSelectBody + `
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $2
`

// ListKeyedCatalogAnchorRelationshipFactRecordsCursorPageQuery is the follow-on
// keyset page of keyed Query B (#12533).
const ListKeyedCatalogAnchorRelationshipFactRecordsCursorPageQuery = keyedCatalogAnchorRelationshipFactSelectBody + `
  AND ((fact.observed_at, fact.fact_id) > ($2, $3))
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $4
`

// loadAnchorScopedRelationshipFactsKeyedBudget executes Query A (keyed um_*) +
// Query B (keyed reference_tokens && $1::text[] when keyedAnchors is true, or
// unindexed legacy LIKE ANY fallback while v3 backfills or for oversized anchors).
func loadAnchorScopedRelationshipFactsKeyedBudget(
	ctx context.Context,
	queryer db.Queryer,
	catalogAnchors []string,
	keyedAnchors bool,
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

	// Query B: exact-token GIN arm (v3) or legacy LIKE ANY arm (v2 during rollout,
	// plus any oversized anchor > MaxCatalogReferenceTokenBytes).
	legacyAnchors := catalogAnchors
	if keyedAnchors {
		var indexedAnchors []string
		indexedAnchors, legacyAnchors = splitCatalogAnchorsByTokenCap(catalogAnchors)
		if len(indexedAnchors) > 0 {
			if err := pageKeyedCatalogAnchorFactsDedup(
				ctx, queryer, appName, indexedAnchors, pageSize, budget, seen, &merged, &stats,
			); err != nil {
				return nil, stats, err
			}
		}
	}
	if len(legacyAnchors) > 0 {
		if likeTerms := buildPayloadAnchorLikeTerms(legacyAnchors); len(likeTerms) > 0 {
			if err := pageCatalogAnchorFactsDedup(
				ctx, queryer, appName, likeTerms, pageSize, budget, seen, &merged, &stats,
			); err != nil {
				return nil, stats, err
			}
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

func pageKeyedCatalogAnchorFactsDedup(
	ctx context.Context,
	queryer db.Queryer,
	appName string,
	anchors []string,
	pageSize int,
	budget RelationshipFactLoadBudget,
	seen map[string]struct{},
	merged *[]facts.Envelope,
	stats *RelationshipFactLoadStats,
) error {
	return pageAnchorScopedDedup(ctx, queryer, appName, pageSize, budget, seen, merged, stats,
		func(cursorSet bool, cursorAt time.Time, cursorID string) (string, []any) {
			if !cursorSet {
				return ListKeyedCatalogAnchorRelationshipFactRecordsFirstPageQuery, []any{array.StringArray(anchors), pageSize}
			}
			return ListKeyedCatalogAnchorRelationshipFactRecordsCursorPageQuery, []any{array.StringArray(anchors), cursorAt, cursorID, pageSize}
		})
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
	return pageAnchorScopedDedup(ctx, queryer, appName, pageSize, budget, seen, merged, stats,
		func(cursorSet bool, cursorAt time.Time, cursorID string) (string, []any) {
			return anchorScopedPageQuery(likeTerms, pageSize, cursorSet, cursorAt, cursorID)
		})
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
	return pageAnchorScopedDedup(ctx, queryer, appName, pageSize, budget, seen, merged, stats,
		func(cursorSet bool, cursorAt time.Time, cursorID string) (string, []any) {
			return keyedUnconditionalMarkerPageQuery(pageSize, cursorSet, cursorAt, cursorID)
		})
}

func pageAnchorScopedDedup(
	ctx context.Context,
	queryer db.Queryer,
	appName string,
	pageSize int,
	budget RelationshipFactLoadBudget,
	seen map[string]struct{},
	merged *[]facts.Envelope,
	stats *RelationshipFactLoadStats,
	buildQuery func(cursorSet bool, cursorAt time.Time, cursorID string) (string, []any),
) error {
	var cursorSet bool
	var cursorAt time.Time
	var cursorID string
	for {
		query, args := buildQuery(cursorSet, cursorAt, cursorID)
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
