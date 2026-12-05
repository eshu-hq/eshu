// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// repositoryFreshnessExcludedScopeKindsSQL lists every declared
// ingestion_scopes.scope_kind in go/internal/scope except KindRepository.
// Only git-parser-core declares fact_kind = 'repository' in go/internal/facts
// (pinned by TestRepositoryFreshnessRepositoryFactsRestrictedToGitProducer and
// TestRepositoryFreshnessExcludedScopeKindsCoverEveryDeclaredScopeKind);
// production git collectors emit repository facts under KindRepository and
// KindRepositoryRef with scope.GitRepositoryScopePrefix, so Arm 1 handles
// prefixed git scopes while Arm 2's NOT LIKE already excludes prefixed
// KindRepositoryRef scopes and this denylist excludes unprefixed
// KindRepositoryRef plus all non-git collector scope kinds.
//
// Replacing the previous CASE WHEN ... IS DISTINCT FROM ... THEN ... ELSE FALSE
// END expression with a plain AND over (scope_kind NOT IN (...) OR scope_kind
// IS NULL) AND scope_id NOT LIKE 'git-repository-scope:%' lets PostgreSQL use
// MCV statistics on scope_kind instead of the 0.5 CASE default selectivity,
// eliminating ~100x candidate-arm overestimation and JIT compilation (>100,000
// cost) on mixed vulnerability_intelligence-dominated stores (#12137).
//
// AC 4 decision (many non-prefixed, non-vulnerability scopes):
//   - Bound Arm 2 by excluding all 17 non-repository ScopeKind constants
//     (account, state_snapshot, ci_cd_run, security_alert, cluster,
//     package_registry, repository_ref, vulnerability_intelligence, etc.)
//     rather than only vulnerability_intelligence. On PG18.6 with 34,280
//     non-prefixed non-repository collector scopes, plain
//     `scope_kind <> 'vulnerability_intelligence'` still estimated 34,545 rows,
//     crossed jit_above_cost (cost=107,244.84, JIT 12.85 ms, 88.69 ms exec),
//     and spilled HashAggregate to disk, whereas this denylist kept Arm 2 at
//     1,530 estimated / 38 actual rows (cost=16,177.98, no JIT, 5.07 ms exec),
//     while keeping legacy/synthetic unprefixed repository scopes ('repository',
//     'repo', empty string, or NULL in nullable test fixtures) intact and explicitly
//     excluding unprefixed repository_ref scopes.
//   - Accept the cost for the remaining hypothetical shape of tens of thousands
//     of unprefixed scope_kind = 'repository' scopes: production git collectors
//     always prepend scope.GitRepositoryScopePrefix
//     (go/internal/collector/repo/git/source_processing.go), so unprefixed
//     repository scopes appear only in legacy or synthetic test fixtures and do
//     not justify dropping legacy compatibility or adding a new partial index
//     on ingestion_scopes.
const repositoryFreshnessExcludedScopeKindsSQL = "" +
	"'" + string(scope.KindAccount) + "', " +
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

// repositoryFreshnessResolveQuery resolves a canonical repository id to the
// (scope_id, generation_id) pair backing GET
// /api/v0/repositories/{id}/freshness (#5143).
//
// Rather than scanning all scope_generations rows through a corpus-wide
// DISTINCT ON CTE, candidate_scopes bounds the search to:
//
//   - Arm 1: the exact canonical git repository scope
//     (scope.GitRepositoryScopePrefix || $1) via ingestion_scopes_pkey,
//     naturally excluding branch-pinned repository_ref ("@<ref>") scopes.
//     A repository must have its canonical scope row (or an unprefixed Arm 2
//     scope) to resolve; branch-only snapshots without a canonical scope
//     intentionally return no row rather than resolving a branch ref as canonical.
//   - Arm 2: non-prefixed, repository-eligible scopes (handling synthetic or
//     legacy scopes whose scope_id does not carry the git prefix, including
//     empty or NULL scope_kind in nullable test fixtures, while excluding all
//     non-repository ScopeKind constants with a planner-estimable NOT IN + AND
//     predicate instead of CASE, #12137).
//
// For each candidate scope, latest_generations resolves
// COALESCE(scope.active_generation_id, latest_gen.generation_id) through a
// single-row LATERAL index lookup on scope_generations_scope_latest_lookup_idx
// (issue #11986), then probes fact_records via fact_records_scope_generation_idx
// for fact_kind = 'repository' and matches COALESCE(repo_id, graph_id, name) =
// $1.
//
// Keying downstream reads on the returned (scope_id, generation_id) pair,
// never repo_id alone, avoids the documented COALESCE-collapse caveat
// (generation_guard.go's backfill.ActiveRepositoryGenerationsQuery doc comment):
// two distinct scopes whose COALESCE(repo_id, graph_id, name) collapses to
// the same value would otherwise share one row.
const repositoryFreshnessResolveQuery = `WITH candidate_scopes AS (
    SELECT
        scope.scope_id,
        scope.active_generation_id
    FROM ingestion_scopes AS scope
    WHERE scope.scope_id = '` + scope.GitRepositoryScopePrefix + `' || $1
    UNION
    SELECT
        scope.scope_id,
        scope.active_generation_id
    FROM ingestion_scopes AS scope
    WHERE (scope.scope_kind NOT IN (` + repositoryFreshnessExcludedScopeKindsSQL + `) OR scope.scope_kind IS NULL)
      AND scope.scope_id NOT LIKE '` + scope.GitRepositoryScopePrefix + `%'
),
latest_generations AS (
    SELECT
        scope.scope_id,
        COALESCE(
            scope.active_generation_id,
            latest_gen.generation_id
        ) AS generation_id
    FROM candidate_scopes AS scope
    JOIN LATERAL (
        SELECT generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = scope.scope_id
        ORDER BY generation.ingested_at DESC, generation.generation_id DESC
        LIMIT 1
    ) AS latest_gen ON TRUE
)
SELECT resolved.scope_id, resolved.generation_id
FROM (
    SELECT
        COALESCE(fact.payload->>'repo_id', fact.payload->>'graph_id', fact.payload->>'name', '') AS repo_id,
        fact.scope_id,
        fact.generation_id,
        fact.observed_at,
        fact.fact_id
    FROM fact_records AS fact
    JOIN latest_generations AS latest
      ON latest.scope_id = fact.scope_id
     AND latest.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'repository'
) AS resolved
WHERE resolved.repo_id = $1
ORDER BY resolved.observed_at DESC, resolved.fact_id DESC
LIMIT 1
`

// repositoryFreshnessGenerationQuery reads the resolved generation's
// lifecycle row plus its owning scope's kind and a display-name-resolved
// repo slug (for the webhook-trigger lookup below), keyed by (scope_id,
// generation_id) -- the ingestion_scopes primary key and
// scope_generations_scope_generation_idx serve this as a single-row,
// index-backed read (Performance Evidence: see this package's README, "Repo
// freshness single-scope composite read (#5143)").
//
// repo_display mirrors buildLiveActivityQuery's source_display expression
// (status_operations.go): repo_slug, then repo_name, then the opaque
// source_key, so the webhook lookup below always has a best-effort
// "owner/repo" identity to match against even when the scope payload is
// sparse.
const repositoryFreshnessGenerationQuery = `
SELECT g.generation_id, g.status, g.trigger_kind, g.is_delta, g.activated_at,
       COALESCE(g.source_commit_sha, ''), g.observed_at,
       s.scope_kind,
       COALESCE(NULLIF(BTRIM(s.payload->>'repo_slug'), ''), NULLIF(BTRIM(s.payload->>'repo_name'), ''), s.source_key) AS repo_display
FROM scope_generations AS g
JOIN ingestion_scopes AS s ON s.scope_id = g.scope_id
WHERE g.scope_id = $1
  AND g.generation_id = $2
`

// repositoryFreshnessStageCountsQuery groups OUTSTANDING fact_work_items rows
// by (stage, status) for the resolved (scope, generation), mirroring
// stageCountsSelect's shape (status_queries.go) scoped to a single
// generation. fact_work_items_scope_generation_idx (scope_id, generation_id,
// status, updated_at DESC) makes this an index-only bounded read (Performance
// Evidence: see this package's README).
//
// The status filter is load-bearing, not cosmetic (#5143 live Compose proof
// regression): outstanding_by_stage is contractually outstanding work only.
// Without it, a fully-built repository's succeeded rows leak into the
// response (observed live as {reducer, succeeded, 15}, {projector,
// succeeded, 1} for a repo whose verdict was already "current"), which would
// make a still-building repo's UI copy count already-finished items as
// "items left". The status set mirrors the "not yet succeeded" set
// generation_liveness_sql.go's drain predicates use (pending, claimed,
// running, retrying, failed, dead_letter) -- everything except succeeded.
//
// deriveRepositoryFreshnessStages (repository_freshness.go) also skips a
// 'succeeded' row when deriving the Reduced/Projected booleans; that is
// deliberate defense in depth, not redundant with this filter. It kept the
// derived verdict/stages correct even while this predicate was missing
// (verdict rendered "current" correctly in the live proof despite the
// outstanding_by_stage leak) and continues to guard the booleans if this
// predicate ever regresses again.
const repositoryFreshnessStageCountsQuery = `
SELECT stage, status, COUNT(*) AS count
FROM fact_work_items
WHERE scope_id = $1
  AND generation_id = $2
  AND status IN ('pending', 'claimed', 'running', 'retrying', 'failed', 'dead_letter')
GROUP BY stage, status
ORDER BY stage, status
`

// repositoryFreshnessSharedPendingQuery groups outstanding
// shared_projection_intents rows by projection_domain for one repository's
// resolved generation.
//
// Performance Evidence (#5143 prove-theory-first, recorded in this
// package's README): keying on repository_id first (the existing
// shared_projection_intents_repo_run_idx (repository_id, source_run_id,
// projection_domain, created_at) index prefix), with generation_id and
// completed_at as residual filters, measured 0.018ms against a 14k-pending
// synthetic flood -- versus 2.3ms for a generation_id-only shape, which has
// no supporting index and degrades linearly with the GLOBAL pending
// backlog rather than this one repository's. Never rewrite this to filter
// on generation_id alone.
const repositoryFreshnessSharedPendingQuery = `
SELECT projection_domain, COUNT(*) AS count
FROM shared_projection_intents
WHERE repository_id = $1
  AND generation_id = $2
  AND completed_at IS NULL
GROUP BY projection_domain
ORDER BY projection_domain
`

// repositoryFreshnessWebhookQuery finds queued or claimed webhook refresh
// triggers for one repository's display identity, most recent first. It is
// bounded (webhook_refresh_triggers_status_idx on (status, updated_at))
// rather than filtered to a single row, because a repository can have more
// than one in-flight trigger (for example a rapid double-push); the caller
// compares each row's target_sha against the resolved generation's observed
// commit to decide whether any represents a push eshu has not started
// building yet.
//
// The LOWER()/LOWER() comparison is load-bearing, not cosmetic (#5148
// under-report nuance): repositoryidentity.RepoSlugFromRemoteURL
// (repositoryidentity/identity.go) lower-cases the owner/repo slug it derives
// from a git remote, and repo_display (repositoryFreshnessGenerationQuery
// above) prefers that lower-cased repo_slug first. Webhook normalizers
// (webhook/normalizer_github.go and its siblings) instead store
// repository_full_name verbatim from the provider payload, which preserves
// the repository owner's actual casing. A case-sensitive equality here would
// silently fail to match any repository whose real name contains uppercase
// characters, under-reporting a genuine unobserved push rather than erring.
// LOWER($1) is also load-bearing, not defensive symmetry: repo_display only
// carries the lower-cased repo_slug on its preferred path -- its fallbacks
// (payload->>'repo_name', then source_key) preserve whatever casing was
// stored, so the parameter side can arrive with uppercase too. Do not relax
// either side. No index on this table covers repository_full_name, so folding
// both sides changes zero index usage and zero query shape.
const repositoryFreshnessWebhookQuery = `
SELECT target_sha, ref, received_at
FROM webhook_refresh_triggers
WHERE status IN ('queued', 'claimed')
  AND LOWER(repository_full_name) = LOWER($1)
ORDER BY received_at DESC, trigger_id DESC
LIMIT 5
`

// repositoryFreshnessLatestGenerationQuery reads rule (d)'s G for #7625: the
// newest observed_at over every generation of the scope, any status. The
// resolved active-else-newest generation is not enough, because a superseded
// or failed generation observed after a selector stopped selecting still
// proves something ingests the scope. It is issued only after rules (a)-(c)
// hold, so a selected or pending scope never pays for it. It is a bitmap scan
// of scope_generation_idx (migration 002) bounded by the scope's retained
// generations; no new index (Performance Evidence: storage/postgres/
// membership's README, "Latest generation read").
const repositoryFreshnessLatestGenerationQuery = `
SELECT MAX(observed_at)
FROM scope_generations
WHERE scope_id = $1
`
