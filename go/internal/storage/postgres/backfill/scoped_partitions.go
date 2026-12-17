// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// This file enumerates the (scope_id, generation_id) partitions the
// deferred-backfill fact load fans out over: the partition type, its listing
// query, and its loader. The per-partition load itself lives in scoped_load.go.
// ScopeGenerationPartition identifies one (scope_id, generation_id) the deferred
// relationship backfill's fact load fans out over (issue #3710). Each partition is
// one scope's latest generation; the pair is the partition key, so two scopes that
// would collapse to the same derived repo_id stay distinct.
type ScopeGenerationPartition struct {
	ScopeID      string
	GenerationID string
}

// excludedNonRelationshipScopeKindsSQL lists every durable ingestion_scopes.scope_kind
// whose collectors cannot emit content, file, or gcp_cloud_relationship facts (or,
// for repository_ref, are isolated from canonical graph projection). Built from
// scope.Kind* constants so the SQL predicate stays in compile-time lockstep with
// go/internal/scope. Using a denylist with (scope.scope_kind NOT IN (...) OR
// scope.scope_kind IS NULL) keeps column MCV statistics usable by the planner
// (unlike wrapping scope_kind in COALESCE), drops >95% of fleet scopes (chiefly
// vulnerability_intelligence), and keeps repository scopes, GCP account scopes,
// future relationship-bearing scope kinds, and synthetic test fixtures with NULL
// or empty scope_kind intact (issue #11830).
const excludedNonRelationshipScopeKindsSQL = "" +
	"'" + string(scope.KindCICDRun) + "', " +
	"'" + string(scope.KindCluster) + "', " +
	"'" + string(scope.KindContainerRegistryRepository) + "', " +
	"'" + string(scope.KindDocumentationSource) + "', " +
	"'" + string(scope.KindEventTrigger) + "', " +
	"'" + string(scope.KindJiraSite) + "', " +
	"'" + string(scope.KindPackageRegistry) + "', " +
	"'" + string(scope.KindPagerDutyAccount) + "', " +
	"'" + string(scope.KindRegion) + "', " +
	"'" + string(scope.KindRepositoryRef) + "', " +
	"'" + string(scope.KindSBOMAttestation) + "', " +
	"'" + string(scope.KindScannerWorker) + "', " +
	"'" + string(scope.KindSecurityAlert) + "', " +
	"'" + string(scope.KindStateSnapshot) + "', " +
	"'" + string(scope.KindVaultCluster) + "', " +
	"'" + string(scope.KindVulnerabilityIntelligence) + "'"

// ExcludedNonRelationshipScopeKindsSQL exports excludedNonRelationshipScopeKindsSQL
// so package-postgres shard and coverage scans share the exact scope-kind filter.
const ExcludedNonRelationshipScopeKindsSQL = excludedNonRelationshipScopeKindsSQL

// ActiveScopeGenerationPartitionsQuery lists every relationship-eligible
// (scope_id, generation_id) matching the COALESCE(active_generation_id, newest
// scope_generations row) contract. The deferred relationship backfill's
// per-scope fact load (issue #3710) partitions on this set rather than on
// ActiveRepositoryGenerationsQuery: the latter filters fact_kind =
// 'repository', so it covers only git scopes and silently omits cloud scopes
// (for example gcp:project:...:relationship:global, scope_kind = 'account')
// that carry gcp_cloud_relationship facts but no repository fact. Keying on
// the (scope_id, generation_id) PAIR also avoids repo_id collapse.
//
// Driving from ingestion_scopes filtered by (scope.scope_kind NOT IN (...) OR
// scope.scope_kind IS NULL) and probing scope_generations_scope_latest_lookup_idx
// through a single-row LATERAL lookup (issues #11830, #11986) drops >95% of
// fleet scopes (chiefly vulnerability_intelligence and repository_ref) before
// touching scope_generations.
const ActiveScopeGenerationPartitionsQuery = `SELECT
    scope.scope_id,
    COALESCE(scope.active_generation_id, latest_gen.generation_id) AS generation_id
FROM ingestion_scopes AS scope
JOIN LATERAL (
    SELECT generation.generation_id
    FROM scope_generations AS generation
    WHERE generation.scope_id = scope.scope_id
    ORDER BY generation.ingested_at DESC, generation.generation_id DESC
    LIMIT 1
) AS latest_gen ON TRUE
WHERE (scope.scope_kind NOT IN (` + excludedNonRelationshipScopeKindsSQL + `) OR scope.scope_kind IS NULL)
  AND COALESCE(scope.active_generation_id, latest_gen.generation_id) IS NOT NULL
ORDER BY scope.scope_id, generation_id
`

// LoadActiveScopeGenerationPartitions returns the (scope_id, generation_id)
// pairs for every relationship-eligible scope's latest generation, sorted by
// (scope_id, generation_id) for a deterministic fan-out order. It is the
// partition source for the deferred relationship backfill's per-scope fact load
// (issue #3710): unlike LoadActiveRepositoryGenerations it does not filter to
// fact_kind = 'repository', so cloud scopes that carry gcp_cloud_relationship
// facts but no repository fact are still partitioned, and it keys on the
// (scope_id, generation_id) pair so no two scopes collapse. Non-relationship
// scope kinds listed in excludedNonRelationshipScopeKindsSQL (chiefly
// vulnerability_intelligence and repository_ref) are excluded (issue #11830),
// matching ActiveRepositoryGenerationsQuery so every content/file/
// gcp_cloud_relationship fact on a canonical scope remains reachable through
// some partition.
//
// The partition set is a start-of-pass snapshot (a single read, not a serializable
// transaction). A generation that activates after the snapshot but before the
// per-scope queries run is picked up on the next deferred pass, since readiness is
// republished each pass; this matches the visibility window of the prior single
// corpus scan and is not a regression.
func LoadActiveScopeGenerationPartitions(
	ctx context.Context,
	queryer db.Queryer,
) ([]ScopeGenerationPartition, error) {
	if queryer == nil {
		return nil, nil
	}

	rows, err := queryer.QueryContext(ctx, ActiveScopeGenerationPartitionsQuery)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var partitions []ScopeGenerationPartition
	for rows.Next() {
		var partition ScopeGenerationPartition
		if err := rows.Scan(&partition.ScopeID, &partition.GenerationID); err != nil {
			return nil, err
		}
		if strings.TrimSpace(partition.ScopeID) == "" || strings.TrimSpace(partition.GenerationID) == "" {
			continue
		}
		partitions = append(partitions, partition)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return partitions, nil
}

const keyedPartitionCandidateProjection = `SELECT
    candidate.fact_id,
    candidate.scope_id,
    candidate.generation_id,
    COALESCE(fact.fact_kind, ''),
    COALESCE(fact.stable_fact_key, ''),
    COALESCE(fact.schema_version, ''),
    COALESCE(fact.collector_kind, ''),
    COALESCE(fact.fencing_token, 0),
    COALESCE(fact.source_confidence, ''),
    COALESCE(fact.source_system, ''),
    COALESCE(fact.source_fact_key, ''),
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    COALESCE(fact.observed_at, TIMESTAMPTZ 'epoch'),
    COALESCE(fact.is_tombstone, TRUE),
    fact.payload
FROM `

const keyedPartitionCandidateJoinTail = ` AS candidate
LEFT JOIN LATERAL (
    SELECT f.*
    FROM fact_records AS f
    WHERE f.fact_id = candidate.fact_id
    LIMIT 1
) AS fact
  ON fact.scope_id = candidate.scope_id
 AND fact.generation_id = candidate.generation_id
 AND fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
 AND fact.is_tombstone = FALSE
ORDER BY candidate.scope_id COLLATE "C" ASC, candidate.generation_id COLLATE "C" ASC, candidate.fact_id COLLATE "C" ASC
`

const keyedPartitionOrderBy = `    ORDER BY ref.scope_id COLLATE "C" ASC, ref.generation_id COLLATE "C" ASC, ref.fact_id COLLATE "C" ASC`

const keyedPartitionMarkerCandidatePrefix = `WITH active_marker_candidates AS MATERIALIZED (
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
      AND COALESCE(scope.active_generation_id, latest_gen.generation_id) = ref.generation_id`

const keyedPartitionAnchorCandidatePrefix = `WITH active_anchor_candidates AS MATERIALIZED (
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
      AND COALESCE(scope.active_generation_id, latest_gen.generation_id) = ref.generation_id`

// ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionFirstPageQuery is
// the first partition-ordered keyset page of Query A (#12941). Pushing
// ORDER BY (scope_id, generation_id, fact_id) and LIMIT inside the candidate
// CTE ensures fact_records_pkey is probed at most pageSize times per page.
const ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionFirstPageQuery = keyedPartitionMarkerCandidatePrefix + "\n" +
	keyedPartitionOrderBy + "\n" +
	"    LIMIT $1\n)\n" +
	keyedPartitionCandidateProjection + "active_marker_candidates" + keyedPartitionCandidateJoinTail

// ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionCursorPageQuery is
// the follow-on partition-ordered keyset page of Query A (#12941).
const ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionCursorPageQuery = keyedPartitionMarkerCandidatePrefix + `
      AND ((ref.scope_id COLLATE "C", ref.generation_id COLLATE "C", ref.fact_id COLLATE "C") > ($1::text COLLATE "C", $2::text COLLATE "C", $3::text COLLATE "C"))
` + keyedPartitionOrderBy + "\n" +
	"    LIMIT $4\n)\n" +
	keyedPartitionCandidateProjection + "active_marker_candidates" + keyedPartitionCandidateJoinTail

// ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionFirstPageQuery is the
// first partition-ordered keyset page of keyed Query B (#12941). Pushing
// ORDER BY and LIMIT inside active_anchor_candidates keeps fact_records_pkey
// probes O(pageSize) per page instead of O(N) per page for high-fanout tokens.
const ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionFirstPageQuery = keyedPartitionAnchorCandidatePrefix + "\n" +
	keyedPartitionOrderBy + "\n" +
	"    LIMIT $2\n)\n" +
	keyedPartitionCandidateProjection + "active_anchor_candidates" + keyedPartitionCandidateJoinTail

// ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionCursorPageQuery is
// the follow-on partition-ordered keyset page of keyed Query B (#12941).
const ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionCursorPageQuery = keyedPartitionAnchorCandidatePrefix + `
      AND ((ref.scope_id COLLATE "C", ref.generation_id COLLATE "C", ref.fact_id COLLATE "C") > ($2::text COLLATE "C", $3::text COLLATE "C", $4::text COLLATE "C"))
` + keyedPartitionOrderBy + "\n" +
	"    LIMIT $5\n)\n" +
	keyedPartitionCandidateProjection + "active_anchor_candidates" + keyedPartitionCandidateJoinTail

// ListOnboardedRepoScopedRelationshipFactRecordsByPartitionFirstPageQuery is
// the first partition-ordered keyset page of the legacy/oversized-anchor LIKE
// ANY fallback (#12941).
const ListOnboardedRepoScopedRelationshipFactRecordsByPartitionFirstPageQuery = anchorScopedRelationshipFactSelectBody + `
ORDER BY fact.scope_id COLLATE "C" ASC, fact.generation_id COLLATE "C" ASC, fact.fact_id COLLATE "C" ASC
LIMIT $2
`

// ListOnboardedRepoScopedRelationshipFactRecordsByPartitionCursorPageQuery is
// the follow-on partition-ordered keyset page of the legacy/oversized-anchor
// LIKE ANY fallback (#12941).
const ListOnboardedRepoScopedRelationshipFactRecordsByPartitionCursorPageQuery = anchorScopedRelationshipFactSelectBody + `
AND ((fact.scope_id COLLATE "C", fact.generation_id COLLATE "C", fact.fact_id COLLATE "C") > ($2::text COLLATE "C", $3::text COLLATE "C", $4::text COLLATE "C"))
ORDER BY fact.scope_id COLLATE "C" ASC, fact.generation_id COLLATE "C" ASC, fact.fact_id COLLATE "C" ASC
LIMIT $5
`

type partitionFactKey struct {
	scopeID      string
	generationID string
	factID       string
}

type partitionFactItem struct {
	envelope facts.Envelope
	rawBytes int
}

func comparePartitionFactKey(a, b partitionFactKey) int {
	if a.scopeID != b.scopeID {
		if a.scopeID < b.scopeID {
			return -1
		}
		return 1
	}
	if a.generationID != b.generationID {
		if a.generationID < b.generationID {
			return -1
		}
		return 1
	}
	if a.factID != b.factID {
		if a.factID < b.factID {
			return -1
		}
		return 1
	}
	return 0
}

type partitionFactStream struct {
	queryer                db.Queryer
	appName                string
	pageSize               int
	budget                 RelationshipFactLoadBudget
	fetchBudget            *pageFetchBudget
	skipTombstoneSentinels bool
	buildQuery             func(cursorSet bool, cursor partitionFactKey) (string, []any)

	buf             []partitionFactItem
	idx             int
	cursorSet       bool
	cursor          partitionFactKey
	eof             bool
	failedPageRows  int64
	failedPageBytes int64
}

func (s *partitionFactStream) peek(ctx context.Context) (*partitionFactItem, error) {
	for s.idx >= len(s.buf) {
		if s.eof {
			return nil, nil
		}
		if err := s.fetchNextPage(ctx); err != nil {
			return nil, err
		}
	}
	return &s.buf[s.idx], nil
}

func (s *partitionFactStream) advance() {
	s.buf[s.idx] = partitionFactItem{}
	s.idx++
}

func (s *partitionFactStream) fetchNextPage(ctx context.Context) error {
	query, args := s.buildQuery(s.cursorSet, s.cursor)
	var page []partitionFactItem
	var rawCount int
	var lastKey partitionFactKey
	var part ScopeGenerationPartition
	var pageRows, pageBytes int64
	var partRows, partBytes int64
	pageErr := s.fetchBudget.run(ctx, func(fetchCtx context.Context) error {
		return runGuardedBackfillQuery(
			fetchCtx, s.queryer, anchorScopedStatementTimeout, s.appName,
			func(q db.Queryer) error {
				rows, err := q.QueryContext(fetchCtx, query, args...)
				if err != nil {
					return err
				}
				defer func() { _ = rows.Close() }()
				for rows.Next() {
					envelope, size, scanErr := ScanFactEnvelopeWithPayloadSize(rows)
					if scanErr != nil {
						return scanErr
					}
					rawCount++
					lastKey = partitionFactKey{
						scopeID:      envelope.ScopeID,
						generationID: envelope.GenerationID,
						factID:       envelope.FactID,
					}
					if s.skipTombstoneSentinels && (envelope.IsTombstone || envelope.FactKind == "") {
						continue
					}
					pageRows++
					pageBytes += int64(size)
					rowPart := ScopeGenerationPartition{ScopeID: envelope.ScopeID, GenerationID: envelope.GenerationID}
					if rowPart != part {
						part, partRows, partBytes = rowPart, 0, 0
					}
					partRows++
					partBytes += int64(size)
					if s.budget.MaxBytes > 0 && partBytes > s.budget.MaxBytes {
						return fmt.Errorf(
							"partition %s/%s: %w",
							part.ScopeID, part.GenerationID, ErrRelationshipFactLoadBudgetExceeded,
						)
					}
					page = append(page, partitionFactItem{envelope: envelope, rawBytes: size})
				}
				return rows.Err()
			},
		)
	})
	if pageErr != nil {
		s.failedPageRows, s.failedPageBytes = pageRows, pageBytes
		return pageErr
	}
	s.buf, s.idx = page, 0
	if rawCount < s.pageSize {
		s.eof = true
		return nil
	}
	s.cursor, s.cursorSet = lastKey, true
	return nil
}

func buildAnchorScopedPartitionStreams(
	ctx context.Context,
	queryer db.Queryer,
	appName string,
	anchorCatalog []relationships.CatalogEntry,
	catalogAnchors []string,
	budget RelationshipFactLoadBudget,
	pageSize int,
	fetchBudget *pageFetchBudget,
) []*partitionFactStream {
	var streams []*partitionFactStream
	addLegacy := func(anchors []string) {
		likeTerms := buildPayloadAnchorLikeTerms(anchors)
		if len(likeTerms) == 0 {
			return
		}
		streams = append(streams, &partitionFactStream{
			queryer: queryer, appName: appName, pageSize: pageSize, budget: budget, fetchBudget: fetchBudget,
			buildQuery: func(cursorSet bool, cursor partitionFactKey) (string, []any) {
				if !cursorSet {
					return ListOnboardedRepoScopedRelationshipFactRecordsByPartitionFirstPageQuery,
						[]any{array.StringArray(likeTerms), pageSize}
				}
				return ListOnboardedRepoScopedRelationshipFactRecordsByPartitionCursorPageQuery,
					[]any{array.StringArray(likeTerms), cursor.scopeID, cursor.generationID, cursor.factID, pageSize}
			},
		})
	}
	addMarker := func() {
		streams = append(streams, &partitionFactStream{
			queryer: queryer, appName: appName, pageSize: pageSize, budget: budget, fetchBudget: fetchBudget,
			skipTombstoneSentinels: true,
			buildQuery: func(cursorSet bool, cursor partitionFactKey) (string, []any) {
				if !cursorSet {
					return ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionFirstPageQuery, []any{pageSize}
				}
				return ListKeyedUnconditionalMarkerRelationshipFactRecordsByPartitionCursorPageQuery,
					[]any{cursor.scopeID, cursor.generationID, cursor.factID, pageSize}
			},
		})
	}
	probeCtx, cancel := context.WithTimeout(ctx, fetchBudget.remaining)
	probeStart := time.Now()
	tier := probeRelationshipReferenceCandidateKeysTier(probeCtx, queryer)
	fetchBudget.remaining -= time.Since(probeStart)
	cancel()
	switch tier {
	case relationshipReferenceCutoverV3Tokens:
		addMarker()
		indexed, oversized := splitCatalogAnchorsByTokenCap(catalogAnchors)
		if len(indexed) > 0 {
			streams = append(streams, &partitionFactStream{
				queryer: queryer, appName: appName, pageSize: pageSize, budget: budget, fetchBudget: fetchBudget,
				skipTombstoneSentinels: true,
				buildQuery: func(cursorSet bool, cursor partitionFactKey) (string, []any) {
					if !cursorSet {
						return ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionFirstPageQuery,
							[]any{array.StringArray(indexed), pageSize}
					}
					return ListKeyedCatalogAnchorRelationshipFactRecordsByPartitionCursorPageQuery,
						[]any{array.StringArray(indexed), cursor.scopeID, cursor.generationID, cursor.factID, pageSize}
				},
			})
		}
		if len(oversized) > 0 {
			addLegacy(oversized)
		}
	case relationshipReferenceCutoverV2Markers:
		addMarker()
		addLegacy(catalogAnchors)
	default:
		addLegacy(backfillRelationshipAnchorTerms(anchorCatalog))
	}
	return streams
}
