// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intents

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	sharedintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
)

const (
	// sharedIntentBatchSize is the number of rows per multi-row INSERT batch.
	// 2000 rows * 12 columns = 24000 parameters per query, well under the
	// Postgres limit of 65535 while reducing code-call intent round trips.
	sharedIntentBatchSize = 2000

	// ColumnsPerSharedIntent is the number of columns in the
	// shared_projection_intents INSERT.
	ColumnsPerSharedIntent = 12
	columnsPerSharedIntent = ColumnsPerSharedIntent
)

// preparedSharedIntentRow holds marshaled data for one shared intent row before batching.
type preparedSharedIntentRow struct {
	intentID         string
	projectionDomain string
	partitionKey     string
	scopeID          string
	acceptanceUnitID string
	repositoryID     string
	sourceRunID      string
	generationID     string
	partitionHash    string
	payloadBytes     []byte
	createdAt        time.Time
	completedAt      any
}

const upsertSharedIntentBatchPrefix = `
INSERT INTO shared_projection_intents (
    intent_id, projection_domain, partition_key, scope_id, acceptance_unit_id,
    repository_id, source_run_id, generation_id, partition_hash, payload,
    created_at, completed_at
) VALUES `

// upsertSharedIntentBatchSuffix is the ON CONFLICT clause of the shared
// projection intent upsert. Its overwrite and advance-only semantics are
// intended (#7323) and pinned by
// TestSharedIntentUpsertCreatedAtLastWriterWinsLive and
// TestRepoDependencyProjectionRunnerReplaysFencedWhenCompletedRunsOnCreatedAtMoves.
//
// Overwritten (last writer wins): every column, including payload and
// created_at. intent_id is derived without created_at
// (sharedintent.Build hashes the identity fields through
// sharedintent.StableIntentID), so a re-emitted intent conflicts on the same
// row and refreshes it in place.
//
// Advance-only: completed_at. COALESCE keeps an existing completed_at, so a
// completed intent stays completed after a retry, while a not-yet-completed row
// takes EXCLUDED.completed_at when the writer supplies one. The upsert never
// reopens (clears) completed_at; reopening stays the explicit act of three
// sites: rebuild/reset (storage/postgres/rebuild/reset), same-generation
// replace (#12724, upsertRepoDependencyRetractIntentSQL), which reopens only
// the retract row of an acceptance unit whose rows the same transaction pruned,
// and stale-epoch backfill (ReopenStaleEpochIntents, Refs #13670), which
// reopens one completed row per active accepted repo_dependency unit whose
// projection_epoch lags behind RepoDependencyProjectionEpoch. A retry is not
// allowed to trigger a repo-wide retract and rewrite.
//
// Why created_at moves: it is the acceptance epoch of the workload replay
// fence (repoDependencyFenceRequests in the reducer hashes each active row's
// intent_id and created_at; the RUNS_ON readiness gate waits on the RUNS_ON
// subset). Only pending intents select an
// acceptance unit (listPendingDomainIntentsSQL filters completed_at IS NULL),
// so moving created_at on a completed row is inert while no pending sibling
// exists. When one does, the runner computes a new fence token, requests one
// fenced workload replay, the workload handler publishes that token, and the
// next cycle rewrites the active rows idempotently. It converges and never
// stalls.
//
// Why created_at is not frozen for completed rows: an older epoch would let a
// token published before the re-upsert satisfy the fence, weakening the
// WorkloadInstance prerequisite for RUNS_ON, and would corrupt created_at
// ordering of pending rows after a rebuild reset reopens them. Why the upsert
// does not reopen: see above. Both alternatives were rejected in the #7323
// ruling; do not change this clause without revisiting it.
const upsertSharedIntentBatchSuffix = `
ON CONFLICT (intent_id) DO UPDATE
SET projection_domain = EXCLUDED.projection_domain,
    partition_key = EXCLUDED.partition_key,
    scope_id = EXCLUDED.scope_id,
    acceptance_unit_id = EXCLUDED.acceptance_unit_id,
    repository_id = EXCLUDED.repository_id,
    source_run_id = EXCLUDED.source_run_id,
    generation_id = EXCLUDED.generation_id,
    partition_hash = EXCLUDED.partition_hash,
    payload = EXCLUDED.payload,
    created_at = EXCLUDED.created_at,
    completed_at = COALESCE(
        shared_projection_intents.completed_at,
        EXCLUDED.completed_at
    )
`

// UpsertIntents inserts or updates shared projection intents using batched
// multi-row INSERT statements. Each batch inserts up to sharedIntentBatchSize
// rows in a single query, reducing round trips to the database.
func (s *SharedIntentStore) UpsertIntents(ctx context.Context, rows []sharedintent.Row) error {
	if len(rows) == 0 {
		return nil
	}

	rows = deduplicateSharedIntentRows(rows)

	prepared := make([]preparedSharedIntentRow, 0, len(rows))
	for _, r := range rows {
		payloadBytes, err := json.Marshal(r.Payload)
		if err != nil {
			return fmt.Errorf("marshal payload: %w", err)
		}

		var completedAt any
		if r.CompletedAt != nil {
			completedAt = *r.CompletedAt
		}

		prepared = append(prepared, preparedSharedIntentRow{
			intentID:         r.IntentID,
			projectionDomain: r.ProjectionDomain,
			partitionKey:     r.PartitionKey,
			scopeID:          sharedIntentScopeID(r),
			acceptanceUnitID: sharedIntentAcceptanceUnitID(r),
			repositoryID:     r.RepositoryID,
			sourceRunID:      r.SourceRunID,
			generationID:     r.GenerationID,
			partitionHash:    strconv.FormatUint(sharedintent.PartitionHashForKey(r.PartitionKey), 10),
			payloadBytes:     payloadBytes,
			createdAt:        r.CreatedAt,
			completedAt:      completedAt,
		})
	}

	for i := 0; i < len(prepared); i += sharedIntentBatchSize {
		end := i + sharedIntentBatchSize
		if end > len(prepared) {
			end = len(prepared)
		}
		if err := upsertSharedIntentBatch(ctx, s.database, prepared[i:end]); err != nil {
			return err
		}
	}

	return nil
}

func deduplicateSharedIntentRows(rows []sharedintent.Row) []sharedintent.Row {
	if len(rows) < 2 {
		return rows
	}

	seen := make(map[string]struct{}, len(rows))
	deduplicated := make([]sharedintent.Row, 0, len(rows))
	for _, row := range rows {
		if _, exists := seen[row.IntentID]; exists {
			continue
		}
		seen[row.IntentID] = struct{}{}
		deduplicated = append(deduplicated, row)
	}

	return deduplicated
}

// upsertSharedIntentBatch inserts one batch of shared intents in one statement.
func upsertSharedIntentBatch(ctx context.Context, database db.ExecQueryer, batch []preparedSharedIntentRow) error {
	if len(batch) == 0 {
		return nil
	}

	args := make([]any, 0, len(batch)*columnsPerSharedIntent)
	var values strings.Builder

	for i, row := range batch {
		if i > 0 {
			values.WriteString(", ")
		}
		offset := i * columnsPerSharedIntent
		fmt.Fprintf(
			&values,
			"($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d::numeric, $%d::jsonb, $%d, $%d)",
			offset+1, offset+2, offset+3, offset+4, offset+5,
			offset+6, offset+7, offset+8, offset+9, offset+10, offset+11, offset+12,
		)

		args = append(
			args,
			row.intentID,
			row.projectionDomain,
			row.partitionKey,
			row.scopeID,
			row.acceptanceUnitID,
			row.repositoryID,
			row.sourceRunID,
			row.generationID,
			row.partitionHash,
			row.payloadBytes,
			row.createdAt,
			row.completedAt,
		)
	}

	query := upsertSharedIntentBatchPrefix + values.String() + upsertSharedIntentBatchSuffix

	if _, err := database.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("upsert shared intent batch (%d intents): %w", len(batch), err)
	}

	return nil
}

// The same-generation replace statements (#12724). The intent statements are
// keyed on the resolver's own (scope_id, source_run_id, projection_domain,
// generation_id); the relationship-table statements on generation_id. Measured
// on PostgreSQL 18.6 (300k rows a table): a custom plan ANDs
// shared_projection_intents_generation_idx with the skip-scanned
// shared_projection_intents_acceptance_lookup_idx; a generic plan uses the
// lookup index alone and filters the scope's retained repo_dependency intents,
// which generation retention bounds. Write intents are the rows whose payload
// action is neither retract nor delete; retract rows are never pruned, so a
// replace cannot prune its own trigger.
const (
	listRepoDependencyOrphanUnitsSQL = `
SELECT DISTINCT acceptance_unit_id
FROM shared_projection_intents
WHERE scope_id = $1
  AND source_run_id = $2
  AND projection_domain = $3
  AND generation_id = $4
  AND intent_id <> ALL($5::text[])
  AND COALESCE(payload->>'action', '') NOT IN ('retract', 'delete')
`
	deleteRepoDependencyOrphanIntentsSQL = `
DELETE FROM shared_projection_intents
WHERE scope_id = $1
  AND source_run_id = $2
  AND projection_domain = $3
  AND generation_id = $4
  AND intent_id <> ALL($5::text[])
  AND COALESCE(payload->>'action', '') NOT IN ('retract', 'delete')
RETURNING acceptance_unit_id, COALESCE(payload->>'target_repo_id', '')
`
	// The resolved prune matches the table's conflict identity, never
	// resolved_id: pre-#8299 rows keep their stored ids (insertResolvedSQL), so
	// an id-keyed prune would delete a kept edge.
	staleResolvedIdentityPredicateSQL = `
WHERE resolved.generation_id = $1
  AND NOT EXISTS (
      SELECT 1
      FROM unnest($2::text[], $3::text[], $4::text[]) AS kept(source_id, target_id, relationship_type)
      WHERE NULLIF(kept.source_id, '') IS NOT DISTINCT FROM COALESCE(resolved.source_entity_id, resolved.source_repo_id)
        AND NULLIF(kept.target_id, '') IS NOT DISTINCT FROM COALESCE(resolved.target_entity_id, resolved.target_repo_id)
        AND kept.relationship_type = resolved.relationship_type
  )`
	listStaleResolvedSourcesSQL = `
SELECT DISTINCT resolved.source_repo_id
FROM resolved_relationships AS resolved` + staleResolvedIdentityPredicateSQL + `
  AND resolved.source_repo_id IS NOT NULL
`
	deleteStaleResolvedSQL = `
DELETE FROM resolved_relationships AS resolved` + staleResolvedIdentityPredicateSQL + `
RETURNING COALESCE(resolved.source_repo_id, ''), COALESCE(resolved.target_repo_id, '')
`
	deleteStaleCandidatesSQL = `
DELETE FROM relationship_candidates
WHERE generation_id = $1
  AND candidate_id <> ALL($2::text[])
`
	// upsertRepoDependencyRetractIntentSQL writes one crossrepo retract row.
	// It is the second reopen site beside rebuild/reset (#7323): $12 true
	// clears completed_at and moves created_at (a new fence epoch) only for a
	// unit whose rows the same transaction pruned; false keeps completed_at
	// exactly like upsertSharedIntentBatchSuffix. Either way the payload's
	// pruned_repo_ids keeps the union of every prune of this generation,
	// so the completion wake can be re-derived after a crash.
	upsertRepoDependencyRetractIntentSQL = `
INSERT INTO shared_projection_intents (
    intent_id, projection_domain, partition_key, scope_id, acceptance_unit_id,
    repository_id, source_run_id, generation_id, partition_hash, payload,
    created_at, completed_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::numeric, $10::jsonb, $11, NULL)
ON CONFLICT (intent_id) DO UPDATE
SET projection_domain = EXCLUDED.projection_domain,
    partition_key = EXCLUDED.partition_key,
    scope_id = EXCLUDED.scope_id,
    acceptance_unit_id = EXCLUDED.acceptance_unit_id,
    repository_id = EXCLUDED.repository_id,
    source_run_id = EXCLUDED.source_run_id,
    generation_id = EXCLUDED.generation_id,
    partition_hash = EXCLUDED.partition_hash,
    payload = EXCLUDED.payload || jsonb_build_object('pruned_repo_ids', (
        SELECT COALESCE(jsonb_agg(DISTINCT merged.repo_id ORDER BY merged.repo_id), '[]'::jsonb)
        FROM (
            SELECT jsonb_array_elements_text(COALESCE(shared_projection_intents.payload->'pruned_repo_ids', '[]'::jsonb))
            UNION
            SELECT jsonb_array_elements_text(COALESCE(EXCLUDED.payload->'pruned_repo_ids', '[]'::jsonb))
        ) AS merged(repo_id)
    )),
    created_at = CASE WHEN $12::boolean THEN EXCLUDED.created_at ELSE shared_projection_intents.created_at END,
    completed_at = CASE WHEN $12::boolean THEN NULL ELSE shared_projection_intents.completed_at END
`
	listRepoDependencyPrunedReposSQL = `
SELECT DISTINCT pruned.repo_id
FROM shared_projection_intents AS intent
CROSS JOIN LATERAL jsonb_array_elements_text(intent.payload->'pruned_repo_ids') AS pruned(repo_id)
WHERE intent.scope_id = $1
  AND intent.source_run_id = $2
  AND intent.projection_domain = $3
  AND intent.generation_id = $4
  AND jsonb_typeof(intent.payload->'pruned_repo_ids') = 'array'
ORDER BY pruned.repo_id
`
	// DeleteStaleResolvedSQL is the sanctioned same-generation resolved prune statement.
	DeleteStaleResolvedSQL = deleteStaleResolvedSQL
	// ListRepoDependencyPrunedReposSQL lists durable pruned repository IDs for a generation.
	ListRepoDependencyPrunedReposSQL = listRepoDependencyPrunedReposSQL
)

func upsertRepoDependencyRetractIntent(
	ctx context.Context,
	database db.Executor,
	row sharedintent.Row,
	prunedRepos []string,
	reopen bool,
) error {
	payload := make(map[string]any, len(row.Payload)+1)
	maps.Copy(payload, row.Payload)
	payload["pruned_repo_ids"] = append([]string{}, prunedRepos...)
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal retract payload: %w", err)
	}
	createdAt := row.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	if _, err := database.ExecContext(ctx, upsertRepoDependencyRetractIntentSQL,
		row.IntentID, row.ProjectionDomain, row.PartitionKey, sharedIntentScopeID(row),
		sharedIntentAcceptanceUnitID(row), row.RepositoryID, row.SourceRunID, row.GenerationID,
		strconv.FormatUint(sharedintent.PartitionHashForKey(row.PartitionKey), 10),
		payloadBytes, createdAt, reopen,
	); err != nil {
		return fmt.Errorf("upsert repo-dependency retract intent %q: %w", row.IntentID, err)
	}
	return nil
}

// resolvedIdentityArrays returns the resolved_relationships conflict identity
// (COALESCE entity/repo ids plus type) of each kept row as parallel arrays.
func resolvedIdentityArrays(resolved []relationships.ResolvedRelationship) ([]string, []string, []string) {
	sources := make([]string, 0, len(resolved))
	targets := make([]string, 0, len(resolved))
	types := make([]string, 0, len(resolved))
	for _, r := range resolved {
		sources = append(sources, cmp.Or(r.SourceEntityID, r.SourceRepoID))
		targets = append(targets, cmp.Or(r.TargetEntityID, r.TargetRepoID))
		types = append(types, string(r.RelationshipType))
	}
	return sources, targets, types
}

func queryReplaceStrings(ctx context.Context, queryer db.Queryer, query string, args ...any) ([]string, error) {
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, rows.Err()
}

func queryReplaceStringPairs(ctx context.Context, queryer db.Queryer, query string, args ...any) ([][2]string, error) {
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out [][2]string
	for rows.Next() {
		var pair [2]string
		if err := rows.Scan(&pair[0], &pair[1]); err != nil {
			return nil, err
		}
		out = append(out, pair)
	}
	return out, rows.Err()
}
