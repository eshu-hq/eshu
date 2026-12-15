# Security CloudTrail Activity Query Surface

## Purpose

`internal/query/security/cloudtrail` implements `GET /api/v0/security/cloudtrail/activity`
over active-generation `aws_cloudtrail_activity_summary` facts stored in
PostgreSQL (Arbiter Ruling 4, `eshu-hq/eshu#12858`).

## Ownership boundary

This package owns request validation (`finding_uid`, `account_id`, `region`,
`anchor_kind`, `anchor_value`, `limit`, `offset`), scoped-token grant
isolation, typed `factschema.DecodeAWSCloudTrailActivitySummary` decoding,
`NOT_OBSERVED` reason classification (`permission_denied` vs `uncollected`),
pagination, and query-layer telemetry. It does not execute AWS SDK calls or
read historical generations.

## Exported surface

- `CapabilitySecurityCloudTrailActivity` (`"security.cloudtrail.activity.list"`)
- `MaxResponseBytes` (`256 * 1024` byte serialized envelope budget)
- `Store`, `NewPostgresStoreWithReadStore(reader db.Queryer) Store`
- `HandleList(w, r, Deps)`
- `Filters`, `ActivitySummaryItem`, `ListResponse`

## Telemetry

- Span: `query.security.cloudtrail_activity`
- Metrics (package-local meter `eshu/go/internal/query/security/cloudtrail`):
  - `eshu_dp_query_security_cloudtrail_activity_duration_seconds` (`outcome`)
  - `eshu_dp_query_security_cloudtrail_activity_errors_total` (`reason`)
