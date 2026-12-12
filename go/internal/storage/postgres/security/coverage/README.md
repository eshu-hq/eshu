# Security Findings Coverage Warnings Store (`go/internal/storage/postgres/security/coverage`)

## Purpose

This package owns the bounded PostgreSQL read model that inspects active
`aws_warning` facts for `CloudSecurityFinding` source services (`guardduty`,
`securityhub`, `inspector2`) and classifies collection gaps into three
categories:

- **Unread** (`GapUnread`): whole-service loader failures (including
  `ClaimBudgetExhausted`), skipped services, and finding-read permission denials
  (`*-findings-unavailable`, `*-account-status-unavailable`).
- **Capped** (`GapCapped`): configured finding-cap truncations
  (`*-findings-cap-truncated`) and finding-list pagination caps/cycles
  (`pagination-cap-truncated` / `pagination-token-cycle` on `ListFindings`,
  `GetFindings`, or `ListDetectors`).
- **Not subscribed** (`GapNotSubscribed`): service-not-subscribed skips
  (`*-not-subscribed`).

Non-finding warnings (such as Inspector2 `posture-truncated`, detector/hub
metadata denials, or non-finding services like `trustedadvisor`, `ec2`, `iam`)
are ignored so they never produce false omissions on findings queries.

## Ownership Boundary

- Owns `ActiveWarningsScopedSQL`, `ActiveWarningsByAccountSQL`,
  `ActiveWarningsAllSQL`, `Filter`, `GapKind`, `GapSummary`, `Store`,
  `NewStore`, `CanonicalFindingService`, and `ClassifyWarningGap`.
- Depends only on `storage/postgres/db`, `storage/postgres/array`,
  `reducer/cloudjoin`, and `security/finding`; never imports `storage/postgres`
  or `internal/query`.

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
  bounds candidate scopes to `MaxScopes` (`2000`) with a truncation sentinel,
  and joins `fact_records` via `LATERAL` seeking
  `(scope_id, generation_id, fact_kind = 'aws_warning')` with
  `is_tombstone = FALSE` on `fact_records_scope_generation_idx` or
  `fact_records_collector_status_active_idx`, bounded to `MaxWarningsPerScope`
  (`64`) finding-service warnings per scope.

## Exported Surface

- `MaxScopes`, `MaxWarningsPerScope`: explicit row bounds.
- `ActiveWarningsScopedSQL`, `ActiveWarningsByAccountSQL`,
  `ActiveWarningsAllSQL`: exported SQL constants verified by live PostgreSQL
  `EXPLAIN (ANALYZE, BUFFERS)` tests.
- `Filter`, `GapKind`, `GapSummary`, `Store`, `NewStore(reader db.Queryer)`,
  `(*Store).SummarizeGaps(ctx, filter)`.
- `CanonicalFindingService(serviceKind string) (string, bool)` and
  `ClassifyWarningGap(...) GapKind`.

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
