# Security remediation progress HTTP package

## Purpose

Serves scan-lapse-safe longitudinal vulnerability remediation diffs and
automated Jira ticket verification verdicts (`#12458`, Refs `#12453`):

- `GET /api/v0/security/remediation/progress`
  (`security.remediation.progress`, MCP tool `get_security_remediation_progress`)

## Ownership boundary

Owns HTTP query parsing, scoped grant enforcement (empty-grant short-circuit
with zero backend reads), active-generation Postgres adapters for
`remediation.WorkItemReader` (`work_item_adapter.go`) and
`remediation.RegressionReader` (`regression_adapter.go`), truth/omissions
assembly, MCP `ResourceOnly` escaped wire-byte response budgeting (trimming
`scan_lapse_warnings` before primary `deltas`, `ticket_verdicts`, and
`unticketed_exposures` sections with explicit `total_scan_lapse_warnings` and
`scan_lapse_warnings_truncated` tracking), and handler OTel telemetry.
Longitudinal diffing and ticket verification algorithms live in
`internal/security/remediation`. Work-item fact payloads decode through
`internal/storage/postgres/facts/payload` (exact-int64).

## Exported surface

- `Handler`, `Handler.Mount`, `NewPostgresEvaluator`
- `CapabilityRemediationProgress`
- `Response`, `SectionPage`, `FilterSummary`, `DefaultMaxScanLapseWarnings`, `DefaultMaxAccounts`
- `SectionAll`, `SectionDeltas`, `SectionTicketVerdicts`, `SectionUnticketedExposures`, `SectionScanLapseWarnings`, `SectionByAccount`
- `PostgresWorkItemReader`, `NewPostgresWorkItemReader`
- `PostgresRegressionReader`, `NewPostgresRegressionReader`

## Telemetry

- Span: `telemetry.SpanQuerySecurityRemediationProgress`
- Metrics (meter `eshu/go/internal/query/security/progress`):
  - `eshu_dp_query_security_remediation_progress_duration_seconds`
  - `eshu_dp_query_security_remediation_progress_errors_total`

## Related docs

- [Remediation progress engine](../../../security/remediation/README.md)
- [Cloud posture Postgres stores](../../../storage/postgres/cloudposture/README.md)
