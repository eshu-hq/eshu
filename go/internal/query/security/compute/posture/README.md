# Fleet compute vulnerability posture HTTP package

## Purpose

Serves bounded, tenant-scoped fleet compute vulnerability posture reads over
`cloud_vulnerability_posture_current` and `cloud_account_metadata_current`
(`#12458`, Refs `#12453`):

- `GET /api/v0/security/compute-posture` (`security.compute_posture.list`,
  MCP tool `list_compute_posture`)
- `GET /api/v0/security/compute-posture/summary`
  (`security.compute_posture.summary`, MCP tool `count_compute_posture`)

## Ownership boundary

Owns HTTP query parsing, validation, scoped grant enforcement, optional ECR
runtime exposure enrichment (`internal/security/exposure`), response-byte
budget enforcement, `pagination.Metadata` emission, and OTel handler telemetry.
SQL storage lives in `internal/storage/postgres/cloudposture`.

## Exported surface

- `Handler`, `Handler.Mount`
- `PostureStore`, `AccountMetadataStore`, `ECRRuntimeReferenceReader`
- `CapabilityComputePostureList`, `CapabilityComputePostureSummary`
- `ListResponse`, `SummaryResponse`, `ResourceItem`, `FilterSummary`

## Telemetry

- Spans: `telemetry.SpanQuerySecurityComputePostureList`,
  `telemetry.SpanQuerySecurityComputePostureSummary`
- Metrics (meter `eshu/go/internal/query/security/compute/posture`):
  - `eshu_dp_query_security_compute_posture_duration_seconds`
  - `eshu_dp_query_security_compute_posture_errors_total`
  - `eshu_dp_query_security_compute_posture_summary_duration_seconds`
  - `eshu_dp_query_security_compute_posture_summary_errors_total`

## Related docs

- [Cloud posture Postgres stores](../../../storage/postgres/cloudposture/README.md)
- [ECR exposure inheritance](../../../security/exposure/README.md)
