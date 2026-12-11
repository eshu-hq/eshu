// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// RelationshipReferenceKeyBackfillPass1SelectV0SQL pages pre-v3
// (keys_version < 3) rows via relationship_reference_candidate_keys_pre_v3_idx
// (migration 490, #12533).
// #nosec G101 -- SQL query constant whose name contains "Pass"; fully-parameterized query, not a credential literal.
const RelationshipReferenceKeyBackfillPass1SelectV0SQL = `
SELECT fact_id
FROM relationship_reference_candidate_keys
WHERE keys_version < 3
  AND fact_id > $1
ORDER BY fact_id ASC
LIMIT $2
`

const hasV0RelationshipReferenceKeysSQL = `
SELECT EXISTS (
    SELECT 1
    FROM relationship_reference_candidate_keys
    WHERE keys_version < 3
)
`

const deleteV0RelationshipReferenceKeysSQL = `
DELETE FROM relationship_reference_candidate_keys
WHERE fact_id = ANY($1::text[])
  AND keys_version < 3
`

// excludedNonRelationshipKeyBackfillScopeKindsSQL excludes scope kinds whose
// collectors cannot emit content, file, or gcp_cloud_relationship facts while
// keeping repository, repository_ref, account, and empty/NULL scope kinds so
// Pass 2 covers every active/latest scope that Query A/Query B can read.
const excludedNonRelationshipKeyBackfillScopeKindsSQL = "" +
	"'" + string(scope.KindCICDRun) + "', " +
	"'" + string(scope.KindCluster) + "', " +
	"'" + string(scope.KindContainerRegistryRepository) + "', " +
	"'" + string(scope.KindDocumentationSource) + "', " +
	"'" + string(scope.KindEventTrigger) + "', " +
	"'" + string(scope.KindJiraSite) + "', " +
	"'" + string(scope.KindPackageRegistry) + "', " +
	"'" + string(scope.KindPagerDutyAccount) + "', " +
	"'" + string(scope.KindRegion) + "', " +
	"'" + string(scope.KindSBOMAttestation) + "', " +
	"'" + string(scope.KindScannerWorker) + "', " +
	"'" + string(scope.KindSecurityAlert) + "', " +
	"'" + string(scope.KindStateSnapshot) + "', " +
	"'" + string(scope.KindVaultCluster) + "', " +
	"'" + string(scope.KindVulnerabilityIntelligence) + "'"

const relationshipReferenceKeyBackfillPartitionsSQL = `
SELECT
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
WHERE (scope.scope_kind NOT IN (` + excludedNonRelationshipKeyBackfillScopeKindsSQL + `) OR scope.scope_kind IS NULL)
  AND COALESCE(scope.active_generation_id, latest_gen.generation_id) IS NOT NULL
ORDER BY scope.scope_id ASC, generation_id ASC
`

const relationshipReferenceKeyBackfillPass2SelectBody = `SELECT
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
FROM fact_records AS fact
WHERE fact.scope_id = $1
  AND fact.generation_id = $2
  AND fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
  AND fact.is_tombstone = FALSE
  AND NOT EXISTS (
      SELECT 1
      FROM relationship_reference_candidate_keys AS ref
      WHERE ref.fact_id = fact.fact_id
        AND ref.scope_id = fact.scope_id
        AND ref.generation_id = fact.generation_id
        AND ref.keys_version >= 3
  )`

// RelationshipReferenceKeyBackfillPass2FirstPageSQL probes one partition for
// missing active/latest non-tombstone rows via fact_records_scope_generation_keyset_idx.
const RelationshipReferenceKeyBackfillPass2FirstPageSQL = relationshipReferenceKeyBackfillPass2SelectBody + `
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $3
`

// RelationshipReferenceKeyBackfillPass2CursorPageSQL continues paging one
// partition after (observed_at, fact_id).
const RelationshipReferenceKeyBackfillPass2CursorPageSQL = relationshipReferenceKeyBackfillPass2SelectBody + `
  AND ((fact.observed_at, fact.fact_id) > ($3, $4))
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $5
`

// RelationshipReferenceKeyBackfillPass3FirstPageSQL walks the first bounded
// batch of relationship_reference_candidate_keys_partition_idx via an
// Index-Only Scan and probes fact_records_pkey via LEFT JOIN LATERAL LIMIT 1.
// #nosec G101 -- SQL query constant whose name contains "Pass"; fully-parameterized query, not a credential literal.
const RelationshipReferenceKeyBackfillPass3FirstPageSQL = `
WITH batch AS MATERIALIZED (
    SELECT keys.scope_id, keys.generation_id, keys.fact_id
    FROM relationship_reference_candidate_keys AS keys
    ORDER BY keys.scope_id ASC, keys.generation_id ASC, keys.fact_id ASC
    LIMIT $1
)
SELECT
    batch.scope_id,
    batch.generation_id,
    batch.fact_id,
    (
        fact.fact_id IS NULL
        OR fact.scope_id <> batch.scope_id
        OR fact.generation_id <> batch.generation_id
        OR fact.is_tombstone = TRUE
        OR fact.fact_kind NOT IN ('content', 'file', 'gcp_cloud_relationship')
    ) AS is_orphan
FROM batch
LEFT JOIN LATERAL (
    SELECT f.fact_id, f.scope_id, f.generation_id, f.is_tombstone, f.fact_kind
    FROM fact_records AS f
    WHERE f.fact_id = batch.fact_id
    LIMIT 1
) AS fact ON TRUE
ORDER BY batch.scope_id ASC, batch.generation_id ASC, batch.fact_id ASC
`

// RelationshipReferenceKeyBackfillPass3CursorPageSQL continues cursor-walking
// relationship_reference_candidate_keys_partition_idx after (scope_id, generation_id, fact_id).
// #nosec G101 -- SQL query constant whose name contains "Pass"; fully-parameterized query, not a credential literal.
const RelationshipReferenceKeyBackfillPass3CursorPageSQL = `
WITH batch AS MATERIALIZED (
    SELECT keys.scope_id, keys.generation_id, keys.fact_id
    FROM relationship_reference_candidate_keys AS keys
    WHERE (keys.scope_id, keys.generation_id, keys.fact_id) > ($1, $2, $3)
    ORDER BY keys.scope_id ASC, keys.generation_id ASC, keys.fact_id ASC
    LIMIT $4
)
SELECT
    batch.scope_id,
    batch.generation_id,
    batch.fact_id,
    (
        fact.fact_id IS NULL
        OR fact.scope_id <> batch.scope_id
        OR fact.generation_id <> batch.generation_id
        OR fact.is_tombstone = TRUE
        OR fact.fact_kind NOT IN ('content', 'file', 'gcp_cloud_relationship')
    ) AS is_orphan
FROM batch
LEFT JOIN LATERAL (
    SELECT f.fact_id, f.scope_id, f.generation_id, f.is_tombstone, f.fact_kind
    FROM fact_records AS f
    WHERE f.fact_id = batch.fact_id
    LIMIT 1
) AS fact ON TRUE
ORDER BY batch.scope_id ASC, batch.generation_id ASC, batch.fact_id ASC
`

const deleteRelationshipReferenceKeyOrphansSQL = `
DELETE FROM relationship_reference_candidate_keys AS keys
WHERE keys.fact_id = ANY($1::text[])
  AND NOT EXISTS (
      SELECT 1
      FROM fact_records AS fact
      WHERE fact.fact_id = keys.fact_id
        AND fact.scope_id = keys.scope_id
        AND fact.generation_id = keys.generation_id
        AND fact.is_tombstone = FALSE
        AND fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
  )
`

const guardedUpsertRelationshipReferenceCandidateKeyPrefix = `
INSERT INTO relationship_reference_candidate_keys (
    fact_id, scope_id, generation_id, source_repo_id, reference_key,
    keys_version, fact_kind, artifact_type_norm, path_norm,
    content_argocd_kind, content_salt_gitfs, flux_git_nonempty,
    um_kind_application, um_artifact_argocd, um_argocd_applications,
    um_argocd_applicationsets, um_flux_git_repositories, reference_tokens
)
SELECT
    v.fact_id, v.scope_id, v.generation_id, v.source_repo_id, v.reference_key,
    v.keys_version, v.fact_kind, v.artifact_type_norm, v.path_norm,
    v.content_argocd_kind, v.content_salt_gitfs, v.flux_git_nonempty,
    v.um_kind_application, v.um_artifact_argocd, v.um_argocd_applications,
    v.um_argocd_applicationsets, v.um_flux_git_repositories, v.reference_tokens
FROM (VALUES `

const guardedUpsertRelationshipReferenceCandidateKeySuffix = `) AS v(
    fact_id, scope_id, generation_id, source_repo_id, reference_key,
    keys_version, fact_kind, artifact_type_norm, path_norm,
    content_argocd_kind, content_salt_gitfs, flux_git_nonempty,
    um_kind_application, um_artifact_argocd, um_argocd_applications,
    um_argocd_applicationsets, um_flux_git_repositories, reference_tokens
)
WHERE EXISTS (
    SELECT 1
    FROM fact_records AS f
    WHERE f.fact_id = v.fact_id
      AND f.scope_id = v.scope_id
      AND f.generation_id = v.generation_id
      AND f.is_tombstone = FALSE
)
` + insertRelationshipReferenceCandidateKeySuffix

type relationshipReferenceOrphanCheckRow struct {
	scopeID      string
	generationID string
	factID       string
	isOrphan     bool
}

// upsertRelationshipReferenceCandidateKeysGuarded sorts rows by
// (scope_id, generation_id, fact_id) to match retention lock order and guards
// every insert with WHERE EXISTS against live non-tombstone fact_records so
// concurrent retention cannot resurrect orphans (#12019).
func upsertRelationshipReferenceCandidateKeysGuarded(
	ctx context.Context,
	database db.ExecQueryer,
	rows []relationshipReferenceCandidateKeyRow,
) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	sorted := append([]relationshipReferenceCandidateKeyRow(nil), rows...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].ScopeID != sorted[j].ScopeID {
			return sorted[i].ScopeID < sorted[j].ScopeID
		}
		if sorted[i].GenerationID != sorted[j].GenerationID {
			return sorted[i].GenerationID < sorted[j].GenerationID
		}
		return sorted[i].FactID < sorted[j].FactID
	})
	var total int64
	for start := 0; start < len(sorted); start += relationshipReferenceCandidateKeyBatchSize {
		end := start + relationshipReferenceCandidateKeyBatchSize
		if end > len(sorted) {
			end = len(sorted)
		}
		n, err := upsertRelationshipReferenceCandidateKeyBatchGuarded(ctx, database, sorted[start:end])
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

func upsertRelationshipReferenceCandidateKeyBatchGuarded(
	ctx context.Context,
	database db.ExecQueryer,
	rows []relationshipReferenceCandidateKeyRow,
) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	args := make([]any, 0, len(rows)*columnsPerRelationshipReferenceCandidateKeyRow)
	var values strings.Builder
	for i, row := range rows {
		if i > 0 {
			values.WriteString(", ")
		}
		offset := i * columnsPerRelationshipReferenceCandidateKeyRow
		if i == 0 {
			fmt.Fprintf(
				&values,
				"($%d::text, $%d::text, $%d::text, $%d::text, $%d::text, $%d::smallint, $%d::text, $%d::text, $%d::text, $%d::boolean, $%d::boolean, $%d::boolean, $%d::boolean, $%d::boolean, $%d::boolean, $%d::boolean, $%d::boolean, $%d::text[])",
				offset+1, offset+2, offset+3, offset+4, offset+5, offset+6, offset+7, offset+8, offset+9,
				offset+10, offset+11, offset+12, offset+13, offset+14, offset+15, offset+16, offset+17, offset+18,
			)
		} else {
			fmt.Fprintf(
				&values,
				"($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d)",
				offset+1, offset+2, offset+3, offset+4, offset+5, offset+6, offset+7, offset+8, offset+9,
				offset+10, offset+11, offset+12, offset+13, offset+14, offset+15, offset+16, offset+17, offset+18,
			)
		}
		args = append(args,
			row.FactID, row.ScopeID, row.GenerationID, row.SourceRepoID, row.ReferenceKey,
			row.KeysVersion, row.FactKind, row.ArtifactTypeNorm, row.PathNorm,
			row.ContentArgoCDKind, row.ContentSaltGitfs, row.FluxGitNonEmpty,
			row.UMKindApplication, row.UMArtifactArgoCD, row.UMArgoCDApplications,
			row.UMArgoCDApplicationsets, row.UMFluxGitRepositories, array.StringArray(row.ReferenceTokens),
		)
	}
	query := guardedUpsertRelationshipReferenceCandidateKeyPrefix + values.String() + guardedUpsertRelationshipReferenceCandidateKeySuffix
	res, err := database.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("guarded upsert relationship reference candidate key batch (%d rows): %w", len(rows), err)
	}
	if res == nil {
		return int64(len(rows)), nil
	}
	n, err := res.RowsAffected()
	if err != nil {
		return int64(len(rows)), nil
	}
	return n, nil
}

func loadV0RelationshipReferenceFactIDs(ctx context.Context, queryer db.Queryer, cursor string, limit int) ([]string, error) {
	rows, err := queryer.QueryContext(ctx, RelationshipReferenceKeyBackfillPass1SelectV0SQL, cursor, limit)
	if err != nil {
		return nil, fmt.Errorf("select v0 relationship reference fact ids: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan v0 relationship reference fact id: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func hasV0RelationshipReferenceKeys(ctx context.Context, queryer db.Queryer) (bool, error) {
	rows, err := queryer.QueryContext(ctx, hasV0RelationshipReferenceKeysSQL)
	if err != nil {
		return false, fmt.Errorf("check v0 relationship reference keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, rows.Err()
	}
	var exists bool
	if err := rows.Scan(&exists); err != nil {
		return false, fmt.Errorf("scan v0 relationship reference keys: %w", err)
	}
	return exists, rows.Err()
}

func loadRelationshipReferenceKeyBackfillPartitions(ctx context.Context, queryer db.Queryer) ([]backfill.ScopeGenerationPartition, error) {
	rows, err := queryer.QueryContext(ctx, relationshipReferenceKeyBackfillPartitionsSQL)
	if err != nil {
		return nil, fmt.Errorf("load relationship reference key backfill partitions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var partitions []backfill.ScopeGenerationPartition
	for rows.Next() {
		var p backfill.ScopeGenerationPartition
		if err := rows.Scan(&p.ScopeID, &p.GenerationID); err != nil {
			return nil, fmt.Errorf("scan relationship reference key backfill partition: %w", err)
		}
		if strings.TrimSpace(p.ScopeID) != "" && strings.TrimSpace(p.GenerationID) != "" {
			partitions = append(partitions, p)
		}
	}
	return partitions, rows.Err()
}

func loadMissingRelationshipReferenceFactsPage(
	ctx context.Context,
	queryer db.Queryer,
	scopeID, generationID string,
	cursorSet bool,
	cursorAt time.Time,
	cursorID string,
	limit int,
) ([]facts.Envelope, error) {
	var (
		rows db.Rows
		err  error
	)
	if !cursorSet {
		rows, err = queryer.QueryContext(ctx, RelationshipReferenceKeyBackfillPass2FirstPageSQL, scopeID, generationID, limit)
	} else {
		rows, err = queryer.QueryContext(ctx, RelationshipReferenceKeyBackfillPass2CursorPageSQL, scopeID, generationID, cursorAt, cursorID, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("select missing relationship reference facts (%s/%s): %w", scopeID, generationID, err)
	}
	defer func() { _ = rows.Close() }()
	var page []facts.Envelope
	for rows.Next() {
		env, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan missing relationship reference fact: %w", scanErr)
		}
		page = append(page, env)
	}
	return page, rows.Err()
}

func loadRelationshipReferenceKeyOrphanBatch(
	ctx context.Context,
	queryer db.Queryer,
	cursorSet bool,
	scopeID, generationID, factID string,
	limit int,
) ([]relationshipReferenceOrphanCheckRow, error) {
	var (
		rows db.Rows
		err  error
	)
	if !cursorSet {
		rows, err = queryer.QueryContext(ctx, RelationshipReferenceKeyBackfillPass3FirstPageSQL, limit)
	} else {
		rows, err = queryer.QueryContext(ctx, RelationshipReferenceKeyBackfillPass3CursorPageSQL, scopeID, generationID, factID, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("select relationship reference key orphan batch: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var batch []relationshipReferenceOrphanCheckRow
	for rows.Next() {
		var item relationshipReferenceOrphanCheckRow
		if err := rows.Scan(&item.scopeID, &item.generationID, &item.factID, &item.isOrphan); err != nil {
			return nil, fmt.Errorf("scan relationship reference key orphan batch: %w", err)
		}
		batch = append(batch, item)
	}
	return batch, rows.Err()
}
