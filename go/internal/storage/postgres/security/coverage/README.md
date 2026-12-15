# Security Findings Coverage Warnings Store (`go/internal/storage/postgres/security/coverage`)

## Purpose

This package owns the bounded PostgreSQL read model that inspects active
`aws_warning` facts for `CloudSecurityFinding` source services (`guardduty`,
`securityhub`, `inspector2`) and classifies collection gaps into three
categories:

- **Unread** (`GapUnread`): whole-service loader failures (`loader-failed`, or
  `loader_failed` with empty effect), claim-budget exhaustion
  (`ClaimBudgetExhausted` on `Load` or empty effect), finding-read permission
  denials (`*-findings-unavailable`, `*-account-status-unavailable`), and
  whole-service `service_skipped` warnings (empty effect, `service-skipped`, or
  `*-unavailable`).
- **Capped** (`GapCapped`): configured finding-cap truncations
  (`*-findings-cap-truncated`) and finding-list pagination caps/cycles
  (`pagination-cap-truncated` / `pagination-token-cycle` on `ListFindings`,
  `GetFindings`, or `ListDetectors`). For `inspector2`, pagination effects
  require `attributes.stream="emission"` so posture-read `ListFindings` page
  caps (`inspector2FoldFindings`, which omit `stream="emission"`) do not trigger
  false `coverage.capped` omissions.
- **Not subscribed** (`GapNotSubscribed`): service-not-subscribed skips
  (`*-not-subscribed`, `*_not_subscribed`, `not-subscribed`, `not_subscribed`).

Non-finding warnings (such as Inspector2 `posture-truncated`,
`inspector2-finding-aggregations-unavailable` / `ListFindingAggregations`
count-aggregation metadata, detector/hub/standards metadata denials, or
non-finding services like `trustedadvisor`, `ec2`, `iam`) are excluded to avoid
false omissions on findings queries.

## Scope Boundary & Caveats

- **Warning-backed boundary**: coverage omissions are strictly warning-backed
  (derived from active-generation `aws_warning` facts). Accounts with
  `DISABLED` Inspector v2 status or GuardDuty regions with zero detectors that
  complete without emitting an `aws_warning` do not trigger `not_subscribed`
  until the collector emits a warning.
- **Pre-emission-split Inspector v2 collectors**: collectors predating the
  Inspector v2 emission split that did not stamp `attributes.stream="emission"`
  on finding-emission pagination warnings will not classify `pagination-cap-truncated`
  or `pagination-token-cycle` as `GapCapped` (explicit
  `inspector2-findings-cap-truncated` warnings still classify as `GapCapped`).
- **Security Hub cross-region aggregation**: when a region filter is supplied,
  SQL pre-filters scopes by `split_part(s.scope_id, ':', 3) IN ($region, 'aws-global')`
  and Go post-filters on effective warning region (`payload.region`, falling
  back to scope region). If Security Hub cross-region finding aggregation
  collects linked-region findings through one aggregator region, collection
  warnings live on the aggregator region scope and will not appear when
  filtering solely by a linked region.

## Ownership Boundary

- `store.go` owns `MaxScopes`, `MaxWarningsPerScope`, `ActiveWarningsScopedSQL`,
  `ActiveWarningsByAccountSQL`, `ActiveWarningsAllSQL`, `Filter`, `GapSummary`,
  `Store`, `NewStore`, and `(*Store).SummarizeGaps`.
- `matrix_sql.go` owns `MaxAttemptsPerScope`, `ActiveMatrixScopedSQL`,
  `ActiveMatrixByAccountSQL`, and `ActiveMatrixAllSQL`.
- `matrix.go` and `matrix_aggregate.go` own `CoverageState`, `AttemptOutcome`,
  `MatrixFilter`, `MatrixRow`, `MatrixSummary`, `MatrixResult`,
  `CanonicalCoverageState`, `EmptyMatrixSummary`, deterministic cell
  aggregation/precedence, and `(*Store).ReadMatrix`.
- `classify.go` owns `GapKind`, `MatrixWarningClass`,
  `CanonicalFindingService`, `CanonicalMatrixService`, `ClassifyWarningGap`,
  and `ClassifyMatrixWarningGap`.
- Depends only on `storage/postgres/db`, `storage/postgres/array`,
  `reducer/cloudjoin`, `facts/cloud`, and `security/finding`; never imports
  `storage/postgres` or `internal/query`.

## Coverage Matrix Semantics (`ReadMatrix`)

`(*Store).ReadMatrix` builds the per-`(account_id, region, source_service)` scan
coverage matrix across `guardduty`, `securityhub`, `inspector2` (including
legacy `inspector`), and `config` strictly from active-generation
`aws_service_attempt` and `aws_warning` facts in `fact_records` joined with
`ingestion_scopes` (reading only the minimal columns granted to
`eshu_api_impact_read`; `aws_scan_status` is not queried).

When multiple signals exist for one `(account_id, region, source_service)` cell,
`attempt_outcome` collapses fail-closed (`failed` > `degraded` > `succeeded` >
`not_attempted`), `last_attempted_at` keeps the latest `observed_at` across
attempts, and `coverage_state` follows deterministic precedence:

1. `not_subscribed`: `aws_warning` classified as `MatrixWarningNotSubscribed`.
2. `failed`: `attempt_outcome == "failed"` or non-budget `loader_failed` warning.
3. `unread`: `ClaimBudgetExhausted`, `*-findings-unavailable`,
   `*-account-status-unavailable`, `service_skipped`, or Config permission denial.
4. `capped`: finding/config cap truncation or finding-list pagination cap/cycle
   (takes precedence over a `degraded` attempt outcome).
5. `unread`: fallback for `attempt_outcome == "degraded"` without a specific gap
   warning (fail-closed; never reported as `covered`).
6. `covered`: `attempt_outcome == "succeeded"` with zero gap warnings.

Non-gap warnings (such as Inspector2 `posture-truncated` or metadata-only
`GetDetector` denials) neither downgrade `covered` nor fabricate matrix rows.
The top-level `MatrixSummary` (`accounts_observed`, `regions_observed`,
`counts_by_state`, `counts_by_service`) rolls up all matched rows before HTTP
pagination slicing.

## Query Contract and Index Expectations

- Scoped queries (`ActiveWarningsScopedSQL`) anchor on `ingestion_scopes_pkey`
  via `s.scope_id = ANY($1::text[])`.
- Unscoped account-filtered queries (`ActiveWarningsByAccountSQL`) anchor on
  `ingestion_scopes_aws_account_region_idx` via
  `s.source_system = 'aws' AND split_part(s.scope_id, ':', 2) = $1`.
- Unscoped unfiltered queries (`ActiveWarningsAllSQL`) anchor on
  `ingestion_scopes_source_idx` via `s.source_system = 'aws'`.
- Every statement restricts to active scopes
  (`s.status = 'active' AND s.active_generation_id IS NOT NULL AND s.active_generation_id <> ''`),
  excludes dedicated non-finding slices (`config`, `health`, `trustedadvisor`,
  `trusted_advisor`, `organizations`, `org`) so they do not consume the scope
  budget, allows `aws-global` scopes through region pre-filtering, bounds
  candidate scopes to `MaxScopes` (`2000`) with a `ScopesTruncated` sentinel,
  and joins `fact_records` via `LATERAL` seeking
  `(scope_id, generation_id, fact_kind = 'aws_warning')` with
  `is_tombstone = FALSE` on `fact_records_scope_generation_idx` or
  `fact_records_collector_status_active_idx`, fetching `MaxWarningsPerScope+1`
  (`65`) rows per scope to detect per-scope warning truncation
  (`WarningsTruncated`).

## Exported Surface

- `MaxScopes`, `MaxAttemptsPerScope`, `MaxWarningsPerScope`: explicit row bounds.
- `ActiveWarningsScopedSQL`, `ActiveWarningsByAccountSQL`,
  `ActiveWarningsAllSQL`, `ActiveMatrixScopedSQL`, `ActiveMatrixByAccountSQL`,
  `ActiveMatrixAllSQL`: exported SQL constants verified by live PostgreSQL
  `EXPLAIN (ANALYZE, BUFFERS)` and restricted-role tests.
- `Filter`, `GapKind`, `GapSummary`, `Store`, `NewStore(reader db.Queryer)`,
  `(*Store).SummarizeGaps(ctx, filter)`.
- `CoverageState`, `AttemptOutcome`, `MatrixWarningClass`, `MatrixFilter`,
  `MatrixRow`, `MatrixSummary`, `MatrixResult`, `CanonicalCoverageState`,
  `EmptyMatrixSummary`, `(*Store).ReadMatrix(ctx, filter)`.
- `CanonicalFindingService`, `CanonicalMatrixService`, `ClassifyWarningGap`,
  and `ClassifyMatrixWarningGap`.

## Required Reader Grants

The three queries read exactly these columns:
`ingestion_scopes(active_generation_id, scope_id, source_system, status)`
and
`fact_records(fact_id, fact_kind, generation_id, is_tombstone, observed_at, payload, scope_id)`.
`coreserve.SecurityFindingsCoverageReadGrants` in `go/coreserve` is the
manifest a host unions into its reader role. In eshu-api the findings
and summary routes run on the impact lane, so the role is
`eshu_api_impact_read`:

```sql
GRANT SELECT (source_system, status) ON public.ingestion_scopes TO eshu_api_impact_read;
GRANT SELECT (observed_at) ON public.fact_records TO eshu_api_impact_read;
```

Grant first, deploy second: the widened census probes incompatible
until the grants land, and the Postgres-legged impact routes serve 503
in that window. Do not grant these columns to `eshu_api_findings_read`
in place of the impact role; that role does not run these queries.

## Telemetry

This package emits no metrics or logs directly; callers in
`go/internal/query/security` own request-level spans, warning logs, and truth
omissions.

## Verification

- Unit tests: `cd go && go test -count=1 ./internal/storage/postgres/security/coverage/...`
- Live PostgreSQL `EXPLAIN (ANALYZE, BUFFERS)` and QA-sized dataset timing proof:
  `TestSecurityFindingsCoverageWarningsExplainLive` in
  `go/internal/query/findings_coverage_live_test.go` (enrolled in the
  `postgres-scheduled` `disposable_query` group; also runnable directly with
  `ESHU_POSTGRES_DSN` or `ESHU_TEST_POSTGRES_DSN`).
- Restricted-role proof: `TestSecurityFindingsCoverageWarningsRestrictedRoleLive`
  in `go/internal/query/findings_coverage_grants_live_test.go` builds its
  roles from `SecurityFindingsCoverageReadGrants` and proves the pre-fix
  impactread column set and any single-column omission fail with
  SQLSTATE 42501, while the full manifest keeps the index-backed plans.
