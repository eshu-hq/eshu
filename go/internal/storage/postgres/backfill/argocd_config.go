// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// argoCDGeneratorConfigFactSelectBody is the shared SELECT body behind the
// ArgoCD config-repo fact reads. The unpaged query and both keyset pages
// derive from it by appending their own tail, so the three statements cannot
// drift apart (issue #11460).
//
// candidate_scopes + config_repo_generations AS MATERIALIZED resolve ONLY the
// target config repositories' active (scope_id, generation_id, fact_kind)
// partitions via a per-scope LATERAL index lookup on
// scope_generations_scope_latest_lookup_idx before joining fact_records (issues
// #11830, #11986), avoiding a corpus-wide DISTINCT ON scan over
// scope_generations. Because this query reads only fact_kind IN ('content',
// 'file'), which are emitted exclusively by repository scopes
// (scope.KindRepository, pinned by
// TestExcludedNonRelationshipScopeKindsNeverEmitRelationshipFactKinds), Arm 2
// excludes all non-repository scopes — including cloud account,
// vulnerability_intelligence, repository_ref, and bootstrap singleton scopes.
// Invariants:
//
//   - Arm 1 matches production git repository scopes directly by exact
//     equality on scope.GitRepositoryScopePrefix || target.repo_id with zero
//     fact_records reads. Because pinned repository_ref scopes append "@<ref>",
//     exact equality naturally excludes them.
//   - Arm 2 covers non-prefixed repository scopes (such as synthetic or legacy
//     fixtures whose scope_id does not carry scope.GitRepositoryScopePrefix or
//     whose scope_kind is empty or NULL) filtered to non-prefixed scope_id and
//     repository, empty, or NULL scope_kind with zero fact_records reads inside
//     the CTE.
//   - Crossing the small resolved partition set with VALUES ('content'), ('file')
//     inside config_repo_generations AS MATERIALIZED keeps both custom and
//     generic plans driving bounded per-partition probes against
//     fact_records_scope_generation_idx with (scope_id, generation_id, fact_kind)
//     in Index Cond, skipping content_entity and other non-config fact kinds at
//     the index level.
const argoCDGeneratorConfigFactSelectBody = `WITH candidate_scopes AS (
    SELECT
        scope.scope_id,
        scope.partition_key,
        scope.active_generation_id
    FROM ingestion_scopes AS scope
    JOIN unnest($1::text[]) AS target(repo_id)
      ON scope.scope_id = '` + scope.GitRepositoryScopePrefix + `' || target.repo_id
    UNION
    SELECT
        scope.scope_id,
        scope.partition_key,
        scope.active_generation_id
    FROM ingestion_scopes AS scope
    WHERE scope.scope_id NOT LIKE '` + scope.GitRepositoryScopePrefix + `%'
      AND (scope.scope_kind IN ('` + string(scope.KindRepository) + `', '') OR scope.scope_kind IS NULL)
),
indexed_config_repos AS MATERIALIZED (
    SELECT
        scope.scope_id,
        COALESCE(scope.active_generation_id, latest_gen.generation_id) AS generation_id,
        scope_idx.has_generator_config
    FROM candidate_scopes AS scope
    JOIN LATERAL (
        SELECT generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = scope.scope_id
        ORDER BY generation.ingested_at DESC, generation.generation_id DESC
        LIMIT 1
    ) AS latest_gen ON TRUE
    JOIN LATERAL (
        SELECT scope_idx.has_generator_config
        FROM argocd_manifest_scope_index AS scope_idx
        WHERE scope_idx.scope_id = scope.scope_id
          AND scope_idx.generation_id = COALESCE(scope.active_generation_id, latest_gen.generation_id)
        LIMIT 1
    ) AS scope_idx ON TRUE
    WHERE COALESCE(scope.active_generation_id, latest_gen.generation_id) IS NOT NULL
` + openRetirementAntiJoinsSQL + `),
config_repo_generations AS MATERIALIZED (
    SELECT
        indexed.scope_id,
        indexed.generation_id,
        kinds.fact_kind
    FROM indexed_config_repos AS indexed
    CROSS JOIN (VALUES ('content'::text), ('file'::text)) AS kinds(fact_kind)
    WHERE indexed.has_generator_config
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
FROM config_repo_generations AS latest
JOIN fact_records AS fact
  ON fact.scope_id = latest.scope_id
 AND fact.generation_id = latest.generation_id
 AND fact.fact_kind = latest.fact_kind
WHERE fact.payload->>'repo_id' = ANY($1)
  AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)
  AND (
        lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yaml'
     OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.yml'
     OR lower(COALESCE(fact.payload->>'content_path', fact.payload->>'relative_path', '')) LIKE '%.json'
      )`

// ListArgoCDGeneratorConfigFactRecordsQuery loads the latest-generation
// content/file facts of an ArgoCD ApplicationSet's git-generator config
// repositories, restricted to the .yaml/.yml/.json paths the generator can match.
//
// It is phase two of the per-commit backfill fact load (issue #3570). The
// marker anchors load the ApplicationSet facts (phase one), but an
// ApplicationSet's synthesized deploy edges depend on config files in the git
// file generator's repoURL, which may be another repository or the control
// repository itself (#7778). Either way the markers do not select them. They
// are keyed in DiscoverEvidence's content index by the config repo's id. Those
// config files reference the newly-onboarded deploy repo only through template
// parameters (team/service/path basename), so neither the alias anchors nor
// the ArgoCD markers select them. Without them the content index is incomplete
// and argocdEvaluatedTemplateSources / argocdConfigIdentityDeploySources
// cannot synthesize the deploy repoURL, dropping the edge. This query reloads
// exactly those config files so the content index is complete.
//
// The path filter is a provable superset of the files the generator can read:
// isArgoCDGitFileGeneratorPath only accepts .yaml/.yml/.json suffixes, so every
// file argocdGeneratorPathMatches could select has one of them. repo_id ANY($1)
// bounds the load to the resolved config repos, and the latest-generation join
// matches the other relationship-fact loaders.
const ListArgoCDGeneratorConfigFactRecordsQuery = argoCDGeneratorConfigFactSelectBody + `
ORDER BY fact.observed_at ASC, fact.fact_id ASC
`

// ListArgoCDGeneratorConfigFactRecordsFirstPageQuery is the first keyset page
// of the config reload: the shipped query with a bounded LIMIT. Later pages
// use the cursor variant below.
const ListArgoCDGeneratorConfigFactRecordsFirstPageQuery = argoCDGeneratorConfigFactSelectBody + `
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $2
`

// ListArgoCDGeneratorConfigFactRecordsCursorPageQuery is the follow-on keyset
// page: the shipped query narrowed to rows after the ($2, $3) cursor with a
// bounded LIMIT. It stays a separate statement from the first page so the row
// comparison is a plain predicate under a generic plan (the #6154 lesson).
const ListArgoCDGeneratorConfigFactRecordsCursorPageQuery = argoCDGeneratorConfigFactSelectBody + `
AND ((fact.observed_at, fact.fact_id) > ($2, $3))
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $4
`

// LookupArgoCDGeneratorConfigScopeIndexCountsQuery counts how many resolved
// candidate config-repository partitions are covered by
// argocd_manifest_scope_index (index_hits) versus absent (unindexed), using
// the same PK-probed LATERAL lookup shape as argoCDGeneratorConfigFactSelectBody
// without touching fact_records (#11942).
const LookupArgoCDGeneratorConfigScopeIndexCountsQuery = `WITH candidate_scopes AS (
    SELECT
        scope.scope_id,
        scope.active_generation_id
    FROM ingestion_scopes AS scope
    JOIN unnest($1::text[]) AS target(repo_id)
      ON scope.scope_id = '` + scope.GitRepositoryScopePrefix + `' || target.repo_id
    UNION
    SELECT
        scope.scope_id,
        scope.active_generation_id
    FROM ingestion_scopes AS scope
    WHERE scope.scope_id NOT LIKE '` + scope.GitRepositoryScopePrefix + `%'
      AND (scope.scope_kind IN ('` + string(scope.KindRepository) + `', '') OR scope.scope_kind IS NULL)
)
SELECT
    COUNT(*) FILTER (WHERE scope_idx.indexed) AS index_hits,
    COUNT(*) FILTER (WHERE scope_idx.indexed IS NULL) AS unindexed
FROM candidate_scopes AS scope
JOIN LATERAL (
    SELECT generation.generation_id
    FROM scope_generations AS generation
    WHERE generation.scope_id = scope.scope_id
    ORDER BY generation.ingested_at DESC, generation.generation_id DESC
    LIMIT 1
) AS latest_gen ON TRUE
LEFT JOIN LATERAL (
    SELECT TRUE AS indexed
    FROM argocd_manifest_scope_index AS scope_idx
    WHERE scope_idx.scope_id = scope.scope_id
      AND scope_idx.generation_id = COALESCE(scope.active_generation_id, latest_gen.generation_id)
    LIMIT 1
) AS scope_idx ON TRUE
WHERE COALESCE(scope.active_generation_id, latest_gen.generation_id) IS NOT NULL
`

func countArgoCDGeneratorConfigScopeIndexCoverage(
	ctx context.Context,
	queryer db.Queryer,
	configRepoIDs []string,
) (indexHits int64, unindexed int64, err error) {
	rows, err := queryer.QueryContext(
		ctx,
		LookupArgoCDGeneratorConfigScopeIndexCountsQuery,
		array.StringArray(configRepoIDs),
	)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		if scanErr := rows.Scan(&indexHits, &unindexed); scanErr != nil {
			return 0, 0, scanErr
		}
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return 0, 0, rowsErr
	}
	return indexHits, unindexed, nil
}

// LoadArgoCDGeneratorConfigFacts loads the latest-generation .yaml/.yml/.json
// content/file facts whose payload repo_id is one of the supplied config repo
// IDs. It returns nil without querying when configRepoIDs is empty, so the
// per-commit backfill skips phase two when no ApplicationSet targets a config
// repo.
//
// The load pages by the (observed_at, fact_id) keyset with a bounded LIMIT
// (issue #11460): every page runs in its own short transaction carrying the
// caller's statement timeout and application_name, committed before the next
// page begins. A page that dies to statement_timeout — or an overall load
// that outlives its context deadline — fails loudly, never silently
// truncating the config set.
func LoadArgoCDGeneratorConfigFacts(
	ctx context.Context,
	queryer db.Queryer,
	configRepoIDs []string,
) ([]facts.Envelope, error) {
	return loadArgoCDGeneratorConfigFactsPaged(ctx, queryer, configRepoIDs, backfillFactPageSize)
}

// loadArgoCDGeneratorConfigFactsPaged is LoadArgoCDGeneratorConfigFacts with
// an explicit page size, so tests can force multi-page loads.
func loadArgoCDGeneratorConfigFactsPaged(
	ctx context.Context,
	queryer db.Queryer,
	configRepoIDs []string,
	pageSize int,
) ([]facts.Envelope, error) {
	if queryer == nil || len(configRepoIDs) == 0 {
		return nil, nil
	}
	if pageSize <= 0 {
		pageSize = backfillFactPageSize
	}

	ctx, cancel := context.WithTimeout(ctx, anchorScopedOverallTimeout)
	defer cancel()
	appName := backfillApplicationName(ctx, backfillApplicationNameFallback)
	inst := argoCDScopeIndexInstrumentsFromContext(ctx)
	loadStart := time.Now()

	var loaded []facts.Envelope
	var cursorSet bool
	var cursorAt time.Time
	var cursorID string
	for {
		var query string
		var args []any
		if !cursorSet {
			query = ListArgoCDGeneratorConfigFactRecordsFirstPageQuery
			args = []any{array.StringArray(configRepoIDs), pageSize}
		} else {
			query = ListArgoCDGeneratorConfigFactRecordsCursorPageQuery
			args = []any{array.StringArray(configRepoIDs), cursorAt, cursorID, pageSize}
		}
		var page []facts.Envelope
		pageErr := runGuardedBackfillQuery(
			ctx, queryer, anchorScopedStatementTimeout, appName,
			func(q db.Queryer) error {
				rows, err := q.QueryContext(ctx, query, args...)
				if err != nil {
					return err
				}
				defer func() { _ = rows.Close() }()
				for rows.Next() {
					envelope, scanErr := ScanFactEnvelope(rows)
					if scanErr != nil {
						return scanErr
					}
					page = append(page, envelope)
				}
				return rows.Err()
			},
		)
		if pageErr != nil {
			recordArgoCDScopeProbeDuration(ctx, inst, "generator_config", "error", time.Since(loadStart))
			if ctx.Err() != nil {
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return nil, backfillTimeoutExceeded(
						"argocd generator config fact load", anchorScopedOverallTimeout, pageErr,
					)
				}
				return nil, pageErr
			}
			if isBackfillTimeoutError(pageErr) {
				return nil, backfillTimeoutExceeded(
					"argocd generator config fact load", anchorScopedStatementTimeout, pageErr,
				)
			}
			return nil, pageErr
		}
		loaded = append(loaded, page...)
		if len(page) < pageSize {
			if inst != nil {
				if hits, unindexed, countErr := countArgoCDGeneratorConfigScopeIndexCoverage(ctx, queryer, configRepoIDs); countErr == nil {
					recordArgoCDScopeIndexLookup(ctx, inst, "generator_config", "index_hit", hits)
					if unindexed > 0 {
						recordArgoCDScopeIndexLookup(ctx, inst, "generator_config", "conservative_unindexed", unindexed)
						slog.WarnContext(
							ctx,
							"argocd_manifest_scope_index_generator_config_unindexed",
							"unindexed_count", unindexed,
							"indexed_candidate_count", hits,
							"config_repo_count", len(configRepoIDs),
						)
					}
				}
			}
			recordArgoCDScopeProbeDuration(ctx, inst, "generator_config", "success", time.Since(loadStart))
			return loaded, nil
		}
		last := page[len(page)-1]
		cursorAt, cursorID, cursorSet = last.ObservedAt, last.FactID, true
	}
}

// MergeRelationshipFacts appends the secondary facts to the primary facts,
// dropping any secondary fact whose FactID already appears in primary so the
// merged slice (the input to DiscoverEvidence) has no duplicate envelopes. A
// config repo's ApplicationSet fact can appear in both the marker-selected phase
// one and the repo-id-scoped phase two, so de-duplication keeps the content index
// and discovery deterministic. Facts with an empty FactID are always kept because
// they carry no stable identity to de-duplicate on.
func MergeRelationshipFacts(primary, secondary []facts.Envelope) []facts.Envelope {
	if len(secondary) == 0 {
		return primary
	}
	seen := make(map[string]struct{}, len(primary))
	for _, envelope := range primary {
		if envelope.FactID != "" {
			seen[envelope.FactID] = struct{}{}
		}
	}
	merged := make([]facts.Envelope, 0, len(primary)+len(secondary))
	merged = append(merged, primary...)
	for _, envelope := range secondary {
		if envelope.FactID != "" {
			if _, ok := seen[envelope.FactID]; ok {
				continue
			}
			seen[envelope.FactID] = struct{}{}
		}
		merged = append(merged, envelope)
	}
	return merged
}
