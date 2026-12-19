// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// This file holds the #12951 single-pass candidate-key source for the v3
// partition stream. The #12941 keyset-paged Query B re-ran the
// reference_tokens GIN scan and the active-generation join on every page,
// which is O(M^2 / pageSize) sidecar work for a widely-referenced repository,
// and on cursor pages the planner abandoned the GIN index for a nested loop
// from ingestion_scopes_pkey across the whole sidecar table. Here each key
// query runs exactly once per stream call and returns only
// (scope_id, generation_id, fact_id) triples; the facts are then hydrated
// per partition through fact_records' primary key in bounded chunks. Key
// memory is O(total candidate keys); payload memory stays O(one chunk).

// candidateKeysActiveScopesHead opens the active-generation CTE shared by both
// key scans. It resolves COALESCE(active_generation_id, newest generation)
// only for the DISTINCT scopes the matched CTE produced, so scope_generations
// is probed once per matched scope and never per ingestion_scopes row.
const candidateKeysActiveScopesHead = `,
active_scopes AS MATERIALIZED (
    SELECT
        scope.scope_id,
        COALESCE(scope.active_generation_id, latest_gen.generation_id) AS generation_id
    FROM (SELECT DISTINCT scope_id FROM `

// candidateKeysActiveScopesTail closes the active-generation CTE and starts
// the key projection; the caller appends the matched CTE name and
// candidateKeysJoinTail.
const candidateKeysActiveScopesTail = `) AS matched
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = matched.scope_id
    JOIN LATERAL (
        SELECT generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = scope.scope_id
        ORDER BY generation.ingested_at DESC, generation.generation_id DESC
        LIMIT 1
    ) AS latest_gen ON TRUE
)
SELECT ref.scope_id, ref.generation_id, ref.fact_id
FROM `

// candidateKeysJoinTail keeps only keys on their scope's active generation and
// orders them bytewise, the order the partition merge consumes.
const candidateKeysJoinTail = ` AS ref
JOIN active_scopes AS active
  ON active.scope_id = ref.scope_id
 AND active.generation_id = ref.generation_id
ORDER BY ref.scope_id COLLATE "C" ASC, ref.generation_id COLLATE "C" ASC, ref.fact_id COLLATE "C" ASC
`

// ListKeyedUnconditionalMarkerCandidateKeysQuery is the single-pass Query A
// key scan (#12951): every active-generation sidecar row carrying an
// unconditional ArgoCD/Flux marker, read once through the partial
// relationship_reference_candidate_keys_unconditional_markers_idx (its
// predicate is repeated verbatim so the planner can match it).
const ListKeyedUnconditionalMarkerCandidateKeysQuery = `WITH matched_markers AS MATERIALIZED (
    SELECT ref.fact_id, ref.scope_id, ref.generation_id
    FROM relationship_reference_candidate_keys AS ref
    WHERE ref.keys_version >= 2
      AND (
        ref.um_kind_application
        OR ref.um_artifact_argocd
        OR ref.um_argocd_applications
        OR ref.um_argocd_applicationsets
        OR ref.um_flux_git_repositories
      )
)` + candidateKeysActiveScopesHead + "matched_markers" + candidateKeysActiveScopesTail + "matched_markers" + candidateKeysJoinTail

// ListKeyedCatalogAnchorCandidateKeysQuery is the single-pass Query B key scan
// (#12951). The exact-token GIN probe (reference_tokens && $1::text[] on
// relationship_reference_candidate_keys_tokens_gin_idx) is isolated in its
// own MATERIALIZED CTE with no scope join, cursor, or LIMIT beside it, so the
// planner cannot trade the GIN index for a scope-driven nested loop.
const ListKeyedCatalogAnchorCandidateKeysQuery = `WITH matched_refs AS MATERIALIZED (
    SELECT ref.fact_id, ref.scope_id, ref.generation_id
    FROM relationship_reference_candidate_keys AS ref
    WHERE ref.keys_version >= 3
      AND ref.reference_tokens && $1::text[]
)` + candidateKeysActiveScopesHead + "matched_refs" + candidateKeysActiveScopesTail + "matched_refs" + candidateKeysJoinTail

// HydratePartitionRelationshipFactRecordsQuery loads one bounded chunk of
// candidate keys, given as three parallel arrays ($1 fact_id, $2 scope_id,
// $3 generation_id) that may span several partitions. Each key is a two-arm
// UNION ALL of exact (domain_family, fact_id) primary-key probes — the code
// arm for fact_kind IN ('content', 'file') and the cloud_infra arm for
// fact_kind = 'gcp_cloud_relationship' — stopping at the first match
// (LIMIT 1). Placing fact_kind inside each arm prevents a non-relationship
// code row from shadowing a cloud_infra row, while globally unique fact_id
// (ADR #11944) prevents cross-family collisions between relationship kinds.
// Post-524/531 fact_records has PK (domain_family, fact_id)
// NOT NULL with no DEFAULT partition, so there is deliberately no
// domain_family IS NULL arm. Rows come back in key order
// (ORDER BY candidate.ord), and the caller passes keys already in bytewise
// (scope_id, generation_id, fact_id) order. The projection is the 16-column
// ScanFactEnvelope shape; orphan keys, tombstones, other fact kinds, and a
// fact_id whose row belongs to another partition than its key are dropped.
const HydratePartitionRelationshipFactRecordsQuery = `SELECT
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
FROM UNNEST($1::text[], $2::text[], $3::text[]) WITH ORDINALITY AS candidate(fact_id, scope_id, generation_id, ord)
JOIN LATERAL (
    (SELECT f.* FROM fact_records AS f WHERE f.domain_family = 'code' AND f.fact_id = candidate.fact_id AND f.fact_kind IN ('content', 'file'))
    UNION ALL
    (SELECT f.* FROM fact_records AS f WHERE f.domain_family = 'cloud_infra' AND f.fact_id = candidate.fact_id AND f.fact_kind = 'gcp_cloud_relationship')
    LIMIT 1
) AS fact ON TRUE
WHERE fact.scope_id = candidate.scope_id
  AND fact.generation_id = candidate.generation_id
  AND fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
  AND fact.is_tombstone = FALSE
ORDER BY candidate.ord
`

// partitionItemSource is one partition-ordered input to
// mergeAnchorScopedPartitionStreams: items arrive in bytewise
// (scope_id, generation_id, fact_id) order, and scannedUnmerged reports the
// rows and bytes already read from the database but not yet consumed by the
// merge, so a failed load still returns everything it scanned.
type partitionItemSource interface {
	peek(ctx context.Context) (*partitionFactItem, error)
	advance()
	scannedUnmerged() (rows, bytes int64)
}

// keyedPartitionStream is the v3 single-pass source (#12951): it runs the
// Query A and Query B key scans once, merges and deduplicates their keys, and
// then hydrates the next pageSize consecutive keys per fetch. A chunk may span
// partitions; budget.MaxBytes is enforced per partition, row by row.
type keyedPartitionStream struct {
	queryer           db.Queryer
	appName           string
	pageSize          int
	budget            RelationshipFactLoadBudget
	fetchBudget       *pageFetchBudget
	indexedAnchors    []string
	excludePartitions map[ScopeGenerationPartition]struct{}

	keysLoaded bool
	keys       []partitionFactKey
	next       int

	buf             []partitionFactItem
	idx             int
	part            ScopeGenerationPartition
	partBytes       int64
	failedPageRows  int64
	failedPageBytes int64
}

func (s *keyedPartitionStream) peek(ctx context.Context) (*partitionFactItem, error) {
	for s.idx >= len(s.buf) {
		if !s.keysLoaded {
			if err := s.loadKeys(ctx); err != nil {
				return nil, err
			}
		}
		if s.next >= len(s.keys) {
			return nil, nil
		}
		if err := s.hydrateNextChunk(ctx); err != nil {
			return nil, err
		}
	}
	return &s.buf[s.idx], nil
}

func (s *keyedPartitionStream) advance() {
	s.buf[s.idx] = partitionFactItem{}
	s.idx++
}

func (s *keyedPartitionStream) scannedUnmerged() (int64, int64) {
	rows, bytes := s.failedPageRows, s.failedPageBytes
	for _, item := range s.buf[s.idx:] {
		rows++
		bytes += int64(item.rawBytes)
	}
	return rows, bytes
}

// loadKeys runs Query A and (when any anchor fits the token cap) Query B once
// each, every scan in its own short guarded snapshot, then sorts and
// deduplicates the union so a fact both queries match is hydrated once.
func (s *keyedPartitionStream) loadKeys(ctx context.Context) error {
	start := time.Now()
	markerKeys, err := s.scanKeys(ctx, ListKeyedUnconditionalMarkerCandidateKeysQuery)
	if err != nil {
		return err
	}
	var anchorKeys []partitionFactKey
	if len(s.indexedAnchors) > 0 {
		anchorKeys, err = s.scanKeys(ctx, ListKeyedCatalogAnchorCandidateKeysQuery, array.StringArray(s.indexedAnchors))
		if err != nil {
			return err
		}
	}
	keys := append(markerKeys, anchorKeys...)
	slices.SortFunc(keys, comparePartitionFactKey)
	keys = slices.Compact(keys)
	var excludedKeys int
	if len(s.excludePartitions) > 0 {
		kept := keys[:0]
		for _, key := range keys {
			part := ScopeGenerationPartition{ScopeID: key.scopeID, GenerationID: key.generationID}
			if _, excluded := s.excludePartitions[part]; excluded {
				excludedKeys++
				continue
			}
			kept = append(kept, key)
		}
		keys = kept
	}
	s.keys, s.keysLoaded = keys, true
	partitions, chunks := summarizePartitionKeys(s.keys, s.pageSize)
	log.Printf(
		"event_name=anchor_scoped_partition_keys.loaded query_a_keys=%d query_b_keys=%d keys=%d excluded_keys=%d partitions=%d hydration_chunks=%d page_size=%d duration_s=%.3f",
		len(markerKeys), len(anchorKeys), len(s.keys), excludedKeys, partitions, chunks, s.pageSize, time.Since(start).Seconds(),
	)
	return nil
}

func (s *keyedPartitionStream) scanKeys(ctx context.Context, query string, args ...any) ([]partitionFactKey, error) {
	var keys []partitionFactKey
	err := s.fetchBudget.run(ctx, func(fetchCtx context.Context) error {
		var scanErr error
		keys, scanErr = scanCandidateKeys(fetchCtx, s.queryer, s.appName, query, args...)
		return scanErr
	})
	return keys, err
}

// scanCandidateKeys runs one single-pass candidate-key scan in its own short
// guarded snapshot and returns only (scope_id, generation_id, fact_id) triples.
func scanCandidateKeys(ctx context.Context, queryer db.Queryer, appName, query string, args ...any) ([]partitionFactKey, error) {
	var keys []partitionFactKey
	err := runGuardedBackfillQuery(ctx, queryer, anchorScopedStatementTimeout, appName, func(q db.Queryer) error {
		rows, err := q.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var key partitionFactKey
			if err := rows.Scan(&key.scopeID, &key.generationID, &key.factID); err != nil {
				return err
			}
			keys = append(keys, key)
		}
		return rows.Err()
	})
	return keys, err
}

// loadKeyedFactsWholeLoadBudget is the v3 per-commit budget consumer (#13037):
// it runs both key scans once, deduplicates the union in key order, and
// hydrates chunks of at most pageSize keys through the two-arm exact-PK
// query. Unlike keyedPartitionStream it charges budget.MaxBytes cumulatively
// across the whole load: every unique hydrated row is counted in stats (the
// breaching row included, but not appended) and the first breach returns
// ErrRelationshipFactLoadBudgetExceeded. The caller keeps the final
// (ObservedAt, FactID) sort and the shared seen set for the legacy arm.
func loadKeyedFactsWholeLoadBudget(ctx context.Context, queryer db.Queryer, appName string, indexedAnchors []string, pageSize int, budget RelationshipFactLoadBudget, seen map[string]struct{}, merged *[]facts.Envelope, stats *RelationshipFactLoadStats) error {
	if pageSize <= 0 {
		pageSize = backfillFactPageSize
	}
	scanStart := time.Now()
	markerKeys, err := scanCandidateKeys(ctx, queryer, appName, ListKeyedUnconditionalMarkerCandidateKeysQuery)
	if err != nil {
		return classifyAnchorScopedPageError(ctx, err)
	}
	var anchorKeys []partitionFactKey
	if len(indexedAnchors) > 0 {
		anchorKeys, err = scanCandidateKeys(ctx, queryer, appName, ListKeyedCatalogAnchorCandidateKeysQuery, array.StringArray(indexedAnchors))
		if err != nil {
			return classifyAnchorScopedPageError(ctx, err)
		}
	}
	keys := append(markerKeys, anchorKeys...)
	slices.SortFunc(keys, comparePartitionFactKey)
	keys = slices.Compact(keys)
	partitions, chunks := summarizePartitionKeys(keys, pageSize)
	log.Printf("event_name=anchor_scoped_budget_keys.loaded query_a_keys=%d query_b_keys=%d keys=%d partitions=%d hydration_chunks=%d page_size=%d duration_s=%.3f",
		len(markerKeys), len(anchorKeys), len(keys), partitions, chunks, pageSize, time.Since(scanStart).Seconds())
	for offset := 0; offset < len(keys); offset += pageSize {
		end := min(offset+pageSize, len(keys))
		if err := hydrateBudgetChunk(ctx, queryer, appName, keys[offset:end], budget, seen, merged, stats); err != nil {
			return err
		}
	}
	return nil
}

// hydrateBudgetChunk hydrates one chunk of candidate keys in key order and
// charges each unique row to the whole-load stats and budget.
func hydrateBudgetChunk(ctx context.Context, queryer db.Queryer, appName string, chunk []partitionFactKey, budget RelationshipFactLoadBudget, seen map[string]struct{}, merged *[]facts.Envelope, stats *RelationshipFactLoadStats) error {
	ids := make([]string, len(chunk))
	scopes := make([]string, len(chunk))
	generations := make([]string, len(chunk))
	for i, key := range chunk {
		ids[i], scopes[i], generations[i] = key.factID, key.scopeID, key.generationID
	}
	err := runGuardedBackfillQuery(ctx, queryer, anchorScopedStatementTimeout, appName, func(q db.Queryer) error {
		rows, err := q.QueryContext(ctx, HydratePartitionRelationshipFactRecordsQuery, array.StringArray(ids), array.StringArray(scopes), array.StringArray(generations))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			envelope, size, scanErr := ScanFactEnvelopeWithPayloadSize(rows)
			if scanErr != nil {
				return scanErr
			}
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
	})
	if err != nil {
		return classifyAnchorScopedPageError(ctx, err)
	}
	return nil
}

// hydrateNextChunk loads the next chunk of at most pageSize consecutive keys,
// which may span partitions. budget.MaxBytes applies to each partition's
// running total: the total resets on the row where the partition changes and
// carries across chunk boundaries, and the breaching row fails the load so no
// later row is scanned. The key cursor moves past the chunk before the query
// runs: a failed chunk ends the stream, so it is never retried, and nothing
// can re-enter it in a loop.
func (s *keyedPartitionStream) hydrateNextChunk(ctx context.Context) error {
	end := min(s.next+s.pageSize, len(s.keys))
	chunkKeys := s.keys[s.next:end]
	s.next = end
	ids := make([]string, len(chunkKeys))
	scopes := make([]string, len(chunkKeys))
	generations := make([]string, len(chunkKeys))
	for i, key := range chunkKeys {
		ids[i], scopes[i], generations[i] = key.factID, key.scopeID, key.generationID
	}
	var chunk []partitionFactItem
	var chunkRows, chunkBytes int64
	err := s.fetchBudget.run(ctx, func(fetchCtx context.Context) error {
		return runGuardedBackfillQuery(
			fetchCtx, s.queryer, anchorScopedStatementTimeout, s.appName,
			func(q db.Queryer) error {
				rows, err := q.QueryContext(fetchCtx, HydratePartitionRelationshipFactRecordsQuery,
					array.StringArray(ids), array.StringArray(scopes), array.StringArray(generations))
				if err != nil {
					return err
				}
				defer func() { _ = rows.Close() }()
				for rows.Next() {
					envelope, size, scanErr := ScanFactEnvelopeWithPayloadSize(rows)
					if scanErr != nil {
						return scanErr
					}
					chunkRows++
					chunkBytes += int64(size)
					if err := s.chargePartition(envelope.ScopeID, envelope.GenerationID, size); err != nil {
						return err
					}
					chunk = append(chunk, partitionFactItem{envelope: envelope, rawBytes: size})
				}
				return rows.Err()
			},
		)
	})
	if err != nil {
		s.failedPageRows, s.failedPageBytes = chunkRows, chunkBytes
		return err
	}
	s.buf, s.idx = chunk, 0
	return nil
}

// chargePartition adds one row to its partition's running byte total,
// starting a new total when the row opens a different partition, and returns
// a partition-named ErrRelationshipFactLoadBudgetExceeded when the total
// passes budget.MaxBytes.
func (s *keyedPartitionStream) chargePartition(scopeID, generationID string, size int) error {
	part := ScopeGenerationPartition{ScopeID: scopeID, GenerationID: generationID}
	if part != s.part {
		s.part, s.partBytes = part, 0
	}
	s.partBytes += int64(size)
	if s.budget.MaxBytes > 0 && s.partBytes > s.budget.MaxBytes {
		return fmt.Errorf("partition %s/%s: %w", scopeID, generationID, ErrRelationshipFactLoadBudgetExceeded)
	}
	return nil
}

// summarizePartitionKeys counts the partitions in a sorted key set and the
// hydration chunks of at most pageSize keys it produces, for the key-scan log
// line.
func summarizePartitionKeys(keys []partitionFactKey, pageSize int) (partitions, chunks int) {
	for i := range keys {
		if i == 0 || keys[i-1].scopeID != keys[i].scopeID || keys[i-1].generationID != keys[i].generationID {
			partitions++
		}
	}
	return partitions, (len(keys) + pageSize - 1) / pageSize
}
