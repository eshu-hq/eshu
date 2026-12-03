// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ListArgoCDBearingPartitionsQuery batch-detects which of a set of candidate
// (scope_id, generation_id) partitions actually hold an ArgoCD ApplicationSet —
// the only evidence shape whose cross-repo config resolution can change when a
// DIFFERENT repo (the external config repo) changes (issue #3624 Track 1 / B',
// design point 4). Such partitions must always reload regardless of memo state.
//
// The signal is deliberately PRECISE, not a substring scan over the bare key
// names "argocd_applications" / "argocd_applicationsets". Those are EMPTY STRUCT
// KEYS that parsed_file_data serializes into EVERY parsed file's payload (even
// when the arrays are empty). A scan over them would flag every partition as
// ArgoCD-bearing and force a full reload each pass — defeating the memo entirely
// (measured: all ~910 partitions matched, versus ~23 genuine ApplicationSet
// holders). Over-selection is safe for the $1 arm of
// ListDeferredScopedRelationshipFactRecordsQuery (the in-memory matcher refines
// it) but catastrophic for this carve-out, whose whole purpose is to reload the
// SMALL genuinely-cross-repo subset and skip the rest.
//
// A partition is ArgoCD-bearing when it has a fact that (a) mentions the ArgoCD
// API group argoproj.io — present in every ApplicationSet manifest's apiVersion,
// in both raw content and parsed source — (b) has a NON-EMPTY parsed
// argocd_applicationsets / argocd_applications array (the parser resolved an
// ApplicationSet), or (c) is a content fact classified artifact_type = argocd.
// This is a provable SUPERSET of genuine ApplicationSet holders (over-detection
// only costs an extra reload; under-detection would drop a cross-repo edge), and
// it never matches the empty struct keys. The jsonb_typeof guards keep the array
// checks safe when the field is null or a scalar rather than an array.
//
// The probe projects one row per matching partition and no payload, and its
// fact_records access is restricted to the caller's candidate partitions — one
// partition per fan-in publication transaction
// (publishDeferredBackfillPartition), never the whole corpus.
//
// Both the latest_generations lookup and the fact_records probe are strictly
// scoped to the caller's candidate partitions (issue #11918):
//   - latest_generations filters `WHERE generation.scope_id = ANY($1::text[])`
//     inside its DISTINCT ON subquery so Postgres probes
//     scope_generations_scope_latest_lookup_idx for only the requested scopes
//     instead of scanning the entire fleet.
//   - fact_records is probed via short-circuiting EXISTS + CROSS JOIN LATERAL
//     (... LIMIT 1) per fact_kind (`unnest(ARRAY['content', 'file',
//     'gcp_cloud_relationship']::text[])`), locking (scope_id, generation_id,
//     fact_kind) into fact_records_scope_generation_idx's Index Cond under both
//     custom and generic plans and stopping on the first matching row.
const ListArgoCDBearingPartitionsQuery = `WITH latest_generations AS (
    SELECT
        latest_gen.scope_id,
        COALESCE(
            scope.active_generation_id,
            latest_gen.generation_id
        ) AS generation_id
    FROM (
        SELECT DISTINCT ON (generation.scope_id)
            generation.scope_id,
            generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = ANY($1::text[])
        ORDER BY generation.scope_id, generation.ingested_at DESC, generation.generation_id DESC
    ) AS latest_gen
    LEFT JOIN ingestion_scopes AS scope
      ON scope.scope_id = latest_gen.scope_id
)
SELECT requested.scope_id, requested.generation_id
FROM (
    SELECT DISTINCT scope_id, generation_id
    FROM unnest($1::text[], $2::text[]) AS candidate(scope_id, generation_id)
) AS requested
JOIN latest_generations AS latest
  ON latest.scope_id = requested.scope_id
 AND latest.generation_id = requested.generation_id
WHERE latest.generation_id IS NOT NULL
  AND EXISTS (
    SELECT 1
    FROM unnest(ARRAY['content', 'file', 'gcp_cloud_relationship']::text[]) AS kinds(fact_kind)
    CROSS JOIN LATERAL (
        SELECT 1
        FROM fact_records AS fact
        WHERE fact.scope_id = requested.scope_id
          AND fact.generation_id = requested.generation_id
          AND fact.fact_kind = kinds.fact_kind
          AND (
            lower(fact.payload::text) LIKE '%argoproj.io%'
            OR (
              jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') = 'array'
              AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applicationsets') > 0
            )
            OR (
              jsonb_typeof(fact.payload -> 'parsed_file_data' -> 'argocd_applications') = 'array'
              AND jsonb_array_length(fact.payload -> 'parsed_file_data' -> 'argocd_applications') > 0
            )
            OR lower(COALESCE(fact.payload ->> 'artifact_type', '')) = 'argocd'
          )
        LIMIT 1
    ) AS matched
  )
`

// LoadArgoCDBearingPartitions returns the subset of candidatePartitions that hold
// a genuine ArgoCD ApplicationSet (#11942), batched in ONE indexed lookup
// against argocd_manifest_scope_index and falling back to
// ListArgoCDBearingPartitionsQuery ONLY for active/latest partitions not yet
// present in argocd_manifest_scope_index. An empty candidate list
// short-circuits without a query.
func LoadArgoCDBearingPartitions(
	ctx context.Context,
	queryer db.Queryer,
	candidatePartitions []ScopeGenerationPartition,
) (map[ScopeGenerationPartition]struct{}, error) {
	if queryer == nil || len(candidatePartitions) == 0 {
		return nil, nil
	}

	inst := argoCDScopeIndexInstrumentsFromContext(ctx)
	start := time.Now()
	bearing, indexedSeen, unindexed, err := queryArgoCDManifestScopeIndex(ctx, queryer, candidatePartitions)
	if err != nil {
		recordArgoCDScopeProbeDuration(ctx, inst, "bearing_probe", "error", time.Since(start))
		return nil, err
	}
	recordArgoCDScopeIndexLookup(ctx, inst, "bearing_probe", "index_hit", int64(len(indexedSeen)))
	recordArgoCDScopeIndexLookup(ctx, inst, "bearing_probe", "fallback", int64(len(unindexed)))

	if len(unindexed) > 0 {
		legacyBearing, legacyErr := queryLegacyArgoCDBearingPartitions(ctx, queryer, unindexed)
		if legacyErr != nil {
			recordArgoCDScopeProbeDuration(ctx, inst, "bearing_probe", "error", time.Since(start))
			return nil, legacyErr
		}
		for partition := range legacyBearing {
			bearing[partition] = struct{}{}
		}
	}

	recordArgoCDScopeProbeDuration(ctx, inst, "bearing_probe", "success", time.Since(start))
	return bearing, nil
}

func queryArgoCDManifestScopeIndex(
	ctx context.Context,
	queryer db.Queryer,
	candidatePartitions []ScopeGenerationPartition,
) (bearing map[ScopeGenerationPartition]struct{}, indexedSeen []ScopeGenerationPartition, unindexed []ScopeGenerationPartition, err error) {
	scopeIDs := make([]string, 0, len(candidatePartitions))
	generationIDs := make([]string, 0, len(candidatePartitions))
	for _, partition := range candidatePartitions {
		scopeIDs = append(scopeIDs, partition.ScopeID)
		generationIDs = append(generationIDs, partition.GenerationID)
	}

	rows, err := queryer.QueryContext(
		ctx,
		LookupArgoCDManifestScopeIndexQuery,
		array.StringArray(scopeIDs),
		array.StringArray(generationIDs),
	)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("lookup argocd manifest scope index for deferred backfill memo gate: %w", err)
	}
	defer func() { _ = rows.Close() }()

	bearing = make(map[ScopeGenerationPartition]struct{})
	for rows.Next() {
		var (
			partition ScopeGenerationPartition
			indexed   bool
			hasArgoCD bool
		)
		if err := rows.Scan(&partition.ScopeID, &partition.GenerationID, &indexed, &hasArgoCD); err != nil {
			return nil, nil, nil, fmt.Errorf("scan argocd manifest scope index row: %w", err)
		}
		if !indexed {
			unindexed = append(unindexed, partition)
			continue
		}
		indexedSeen = append(indexedSeen, partition)
		if hasArgoCD {
			bearing[partition] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, fmt.Errorf("iterate argocd manifest scope index rows: %w", err)
	}
	return bearing, indexedSeen, unindexed, nil
}

func queryLegacyArgoCDBearingPartitions(
	ctx context.Context,
	queryer db.Queryer,
	candidatePartitions []ScopeGenerationPartition,
) (map[ScopeGenerationPartition]struct{}, error) {
	return queryArgoCDBearingPartitionsWithSQL(ctx, queryer, ListArgoCDBearingPartitionsQuery, candidatePartitions)
}

func queryArgoCDBearingPartitionsWithSQL(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	candidatePartitions []ScopeGenerationPartition,
) (map[ScopeGenerationPartition]struct{}, error) {
	scopeIDs := make([]string, 0, len(candidatePartitions))
	generationIDs := make([]string, 0, len(candidatePartitions))
	for _, partition := range candidatePartitions {
		scopeIDs = append(scopeIDs, partition.ScopeID)
		generationIDs = append(generationIDs, partition.GenerationID)
	}

	rows, err := queryer.QueryContext(
		ctx,
		query,
		array.StringArray(scopeIDs),
		array.StringArray(generationIDs),
	)
	if err != nil {
		return nil, fmt.Errorf("load argocd-bearing partitions for deferred backfill memo gate: %w", err)
	}
	defer func() { _ = rows.Close() }()

	bearing := make(map[ScopeGenerationPartition]struct{})
	for rows.Next() {
		var partition ScopeGenerationPartition
		if err := rows.Scan(&partition.ScopeID, &partition.GenerationID); err != nil {
			return nil, fmt.Errorf("scan argocd-bearing partition: %w", err)
		}
		bearing[partition] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate argocd-bearing partitions: %w", err)
	}

	return bearing, nil
}

// deferredPartitionMemoGateResult splits a pass's partitions into the subset that
// can skip the fact load (memo hit: committed under the same catalog fingerprint)
// and the subset that must load (memo miss or catalog changed).
type deferredPartitionMemoGateResult struct {
	ToLoad  []ScopeGenerationPartition
	Skipped []ScopeGenerationPartition
}

// ApplyDeferredPartitionMemoGate decides, for each candidate partition, whether
// its fact load can be skipped this pass (issue #3624 Track 1 / B'). A partition
// is skipped only when it already has a memo row (its backward evidence
// previously committed) whose catalog_fingerprint equals the current pass's
// fingerprint.
//
// The ArgoCD carve-out is enforced entirely on the WRITE side
// (writeDeferredBackfillPartitionMemos never records a memo row for an
// ArgoCD-bearing partition), so this read-side gate needs no ArgoCD probe: an
// ArgoCD-bearing partition simply never has a memo row and therefore always
// falls into ToLoad. That keeps the gate a single indexed memo lookup per pass —
// no per-partition payload scan — which is the entire point of the memo (a
// re-detection scan over every skip candidate would re-serialize the payloads
// the memo exists to avoid touching).
//
// A partition with no memo row is a miss and always loads, matching the legacy
// full-load contract exactly when the memo table is empty. The causes are
// bootstrap, never-before-committed, ArgoCD-bearing, and — since publication
// moved into the fan-in — a pass that committed the partition's evidence but
// withheld publication, because a sibling batch failed or was canceled, the
// fan-in itself failed, the generation advanced under it, or the process died
// before the fan-in ran. That last group is the recoverable direction the fan-in
// depends on: the evidence is durable, the reload re-derives it, and the
// re-upsert is a content-addressed no-op.
func ApplyDeferredPartitionMemoGate(
	ctx context.Context,
	memoStore *deferredBackfillPartitionMemoStore,
	partitions []ScopeGenerationPartition,
	currentFingerprint string,
	instruments *telemetry.Instruments,
) (deferredPartitionMemoGateResult, error) {
	if len(partitions) == 0 {
		return deferredPartitionMemoGateResult{}, nil
	}

	memos, err := memoStore.LookupMany(ctx, partitions)
	if err != nil {
		return deferredPartitionMemoGateResult{}, fmt.Errorf("lookup deferred backfill partition memos: %w", err)
	}

	result := deferredPartitionMemoGateResult{
		ToLoad:  make([]ScopeGenerationPartition, 0, len(partitions)),
		Skipped: make([]ScopeGenerationPartition, 0, len(partitions)),
	}
	for _, partition := range partitions {
		fingerprint, memoized := memos[partition]
		if memoized && fingerprint == currentFingerprint {
			result.Skipped = append(result.Skipped, partition)
			continue
		}
		result.ToLoad = append(result.ToLoad, partition)
	}

	if instruments != nil {
		instruments.DeferredBackfillPartitionsSkipped.Add(ctx, int64(len(result.Skipped)),
			metric.WithAttributes(attribute.String("reason", "catalog_unchanged")))
		instruments.DeferredBackfillPartitionsLoaded.Add(ctx, int64(len(result.ToLoad)),
			metric.WithAttributes(attribute.String("reason", "memo_miss")))
	}
	log.Printf(
		"deferred_backfill_partition_memo_gate_completed candidate_partitions=%d skipped=%d loaded=%d",
		len(partitions), len(result.Skipped), len(result.ToLoad),
	)

	return result, nil
}

// preLockArgoCDProbe holds the result of probing an already-active (immutable)
// partition before acquiring its exclusive repository advisory locks (#11918).
// probed is true only when the generation was observed in status = 'active'
// BEFORE LoadArgoCDBearingPartitions ran, which guarantees no same-ID pending
// retry can mutate its facts after the probe.
type preLockArgoCDProbe struct {
	probed  bool
	bearing bool
}

// probeArgoCDBearingBeforeLock runs the ArgoCD-bearing probe outside the
// fan-in's exclusive advisory-lock transaction when the target generation is
// already active and therefore immutable (upsertScopeGenerationQuery guards
// in-place retries with WHERE status = 'pending'). Non-active generations
// (such as pending) leave probed = false so the locked transaction probes
// them directly against the commit snapshot.
func probeArgoCDBearingBeforeLock(
	ctx context.Context,
	queryer db.Queryer,
	partition ScopeGenerationPartition,
) (preLockArgoCDProbe, error) {
	if queryer == nil {
		return preLockArgoCDProbe{}, nil
	}
	activeGeneration, status, err := LoadActiveGenerationStateForScope(ctx, queryer, partition.ScopeID)
	if err != nil {
		return preLockArgoCDProbe{}, fmt.Errorf("check generation status for scope %q before readiness lock: %w", partition.ScopeID, err)
	}
	if activeGeneration != partition.GenerationID || status != string(scope.GenerationStatusActive) {
		return preLockArgoCDProbe{}, nil
	}
	probeStart := time.Now()
	argoCDBearing, err := LoadArgoCDBearingPartitions(ctx, queryer, []ScopeGenerationPartition{partition})
	recordArgoCDProbe(ctx, time.Since(probeStart))
	if err != nil {
		return preLockArgoCDProbe{}, fmt.Errorf("check argocd-bearing partitions before memo write: %w", err)
	}
	_, bearing := argoCDBearing[partition]
	return preLockArgoCDProbe{probed: true, bearing: bearing}, nil
}

// writeDeferredBackfillPartitionMemoForStatus persists the partition memo row
// inside the fan-in transaction. When the partition was already probed while
// active before the lock and is still active under the lock, the pre-lock
// verdict is reused without running ListArgoCDBearingPartitionsQuery under
// exclusive repository advisory locks (#11918). Otherwise (pending/mutable
// generations or callers without a base queryer), it falls back to the scoped
// in-transaction probe.
func writeDeferredBackfillPartitionMemoForStatus(
	ctx context.Context,
	tx db.Transaction,
	partition ScopeGenerationPartition,
	activeStatus string,
	preProbe preLockArgoCDProbe,
	catalogFingerprint string,
	committedAt time.Time,
) error {
	if preProbe.probed && activeStatus == string(scope.GenerationStatusActive) {
		if preProbe.bearing {
			return nil
		}
		if err := NewDeferredBackfillPartitionMemoStore(tx).Upsert(ctx, []deferredBackfillPartitionMemoRow{{
			ScopeID:            partition.ScopeID,
			GenerationID:       partition.GenerationID,
			CatalogFingerprint: catalogFingerprint,
			CommittedAt:        committedAt,
		}}); err != nil {
			return fmt.Errorf("upsert deferred backfill partition memos: %w", err)
		}
		return nil
	}
	return writeDeferredBackfillPartitionMemos(ctx, tx, []ScopeGenerationPartition{partition}, catalogFingerprint, committedAt)
}

// writeDeferredBackfillPartitionMemos upserts the memo rows for the partitions
// the caller is publishing, EXCLUDING any ArgoCD-bearing partition so the memo
// table never claims completion for a partition the pass must always reload
// (see ListArgoCDBearingPartitionsQuery).
//
// It runs inside the fan-in publication transaction
// (publishDeferredBackfillPartition), NOT inside an evidence batch. The memo row
// therefore commits atomically with that partition's phase row, and both commit
// strictly AFTER every evidence batch contributing to the partition has already
// committed in its own earlier transaction. A memo row consequently never exists
// without complete evidence and readiness behind it. The reverse — committed
// evidence with no memo row — is the tolerated, self-healing direction: such a
// partition is a gate MISS in ApplyDeferredPartitionMemoGate and reloads on the
// next pass.
//
// The ArgoCD-bearing check is one batched query over the caller's candidate set
// — never the whole corpus — and runs in this transaction so it observes a
// snapshot consistent with the MEMO WRITE it gates. That is deliberately not the
// evidence write's snapshot, which is earlier: a partition that became
// ArgoCD-bearing between its evidence commit and this transaction is seen as
// bearing here and denied a memo row, which is the safe direction, because a
// missing memo only costs a reload.
func writeDeferredBackfillPartitionMemos(
	ctx context.Context,
	tx db.Transaction,
	candidates []ScopeGenerationPartition,
	catalogFingerprint string,
	committedAt time.Time,
) error {
	probeStart := time.Now()
	argoCDBearing, err := LoadArgoCDBearingPartitions(ctx, tx, candidates)
	recordArgoCDProbe(ctx, time.Since(probeStart))
	if err != nil {
		return fmt.Errorf("check argocd-bearing partitions before memo write: %w", err)
	}

	rows := make([]deferredBackfillPartitionMemoRow, 0, len(candidates))
	for _, partition := range candidates {
		if _, bearing := argoCDBearing[partition]; bearing {
			continue
		}
		rows = append(rows, deferredBackfillPartitionMemoRow{
			ScopeID:            partition.ScopeID,
			GenerationID:       partition.GenerationID,
			CatalogFingerprint: catalogFingerprint,
			CommittedAt:        committedAt,
		})
	}
	if len(rows) == 0 {
		return nil
	}

	if err := NewDeferredBackfillPartitionMemoStore(tx).Upsert(ctx, rows); err != nil {
		return fmt.Errorf("upsert deferred backfill partition memos: %w", err)
	}
	return nil
}
