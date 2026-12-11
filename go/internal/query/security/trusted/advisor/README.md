# Trusted Advisor HTTP package

## Purpose

Serves bounded, tenant-scoped AWS Trusted Advisor checks and flagged resource
reads over `cloud_trusted_advisor_checks_current` and
`cloud_trusted_advisor_resources_current` (`#12458`, Refs `#12453`):

- `GET /api/v0/security/trusted-advisor/checks/summary`
  (`security.trusted_advisor.checks.summary`, MCP `count_trusted_advisor_checks`)
- `GET /api/v0/security/trusted-advisor/checks`
  (`security.trusted_advisor.checks.list`, MCP `list_trusted_advisor_checks`)
- `GET /api/v0/security/trusted-advisor/resources`
  (`security.trusted_advisor.resources.list`, MCP `list_trusted_advisor_resources`)

## Ownership boundary

Owns HTTP query parsing, validation, scoped grant enforcement, `pagination.Metadata`
emission, MCP `ResourceOnly` escaped wire-byte response budgeting, and handler
OTel telemetry. SQL persistence and rollups live in
`internal/storage/postgres/cloudposture`.

## Exported surface

- `Handler`, `Handler.Mount`, `Store`
- `CapabilityChecksSummary`, `CapabilityChecksList`, `CapabilityResourcesList`
- `CheckSummaryResponse`, `CheckListResponse`, `ResourceListResponse`

## Telemetry

- Spans:
  - `telemetry.SpanQuerySecurityTrustedAdvisorSummary`
  - `telemetry.SpanQuerySecurityTrustedAdvisorChecks`
  - `telemetry.SpanQuerySecurityTrustedAdvisorResources`
- Metrics (meter `eshu/go/internal/query/security/trusted/advisor`):
  - `eshu_dp_query_security_trusted_advisor_summary_duration_seconds` / `_errors_total`
  - `eshu_dp_query_security_trusted_advisor_checks_duration_seconds` / `_errors_total`
  - `eshu_dp_query_security_trusted_advisor_resources_duration_seconds` / `_errors_total`

## Related docs

- [Cloud posture Postgres stores](../../../storage/postgres/cloudposture/README.md)
