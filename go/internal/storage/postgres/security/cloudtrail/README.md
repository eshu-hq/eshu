# PostgreSQL Security CloudTrail Activity Store

## Purpose

`internal/storage/postgres/security/cloudtrail` reads active-generation
`aws_cloudtrail_activity_summary` facts and `LookupEvents`
`permission_denied` `aws_warning` probes from PostgreSQL for
`GET /api/v0/security/cloudtrail/activity` (Arbiter Ruling 4,
`eshu-hq/eshu#12858`).

## Ownership boundary

This package owns only bounded, read-only PostgreSQL queries over
`ingestion_scopes` and `fact_records` anchored on existing indexes
(`ingestion_scopes_pkey`, `ingestion_scopes_aws_account_region_idx`,
`ingestion_scopes_source_idx`, `fact_records_scope_generation_idx`). It does
not own HTTP routing, authz middleware, or `factschema` payload decoding —
the query handler package `internal/query/security/cloudtrail` decodes raw
payload rows through `factschema.DecodeAWSCloudTrailActivitySummary`.

## Exported surface

- `NewStore(reader db.Queryer) *Store`
- `Store.ListActiveSummaries(ctx, Filter) (ActiveSummaryPage, error)`
- `Store.HasLookupPermissionDenied(ctx, Filter) (bool, error)`
- `Filter`, `RawSummaryRow`, `ActiveSummaryPage`
- `MaxScopes`, `MaxRowsPerScope`

## Gotchas / invariants

- **Active-generation only**: every query filters `fr.generation_id = bs.active_generation_id`
  and `fr.is_tombstone = FALSE` so prior generations are never returned.
- **Scoped grant isolation**: when `Filter.Scoped` is true and
  `AllowedScopeIDs` is empty, both methods short-circuit with zero SQL queries.
- **Least-privilege columns**: queries touch only columns already covered by
  `eshu_api_impact_read` and `coreserve.SecurityFindingsCoverageReadGrants`.
