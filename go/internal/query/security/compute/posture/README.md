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

Owns HTTP query parsing, validation, scoped grant enforcement, ECR runtime
exposure enrichment (`internal/security/exposure` over the graph-backed
`GraphECRRuntimeReferenceReader`: batched, scope-filtered Neo4j reads of
active ECS task, Lambda function, and Kubernetes workload digest references,
fail-closed on unknown runtime exposure), response-byte budget enforcement,
`pagination.Metadata` emission, and OTel handler telemetry. SQL storage lives
in `internal/storage/postgres/cloudposture`. Both core wiring
(`wireCoreCloudPostureSecurityHandlers`) and `cmd/eshu-local-api`
(`wireCloudPostureSecurityHandlers`) bind the graph reader whenever one is
configured and leave `ECRReferences` nil otherwise, which keeps the
`ecr_runtime_exposure`/`enrichment_unconfigured` omission. Active Lambda and
backend `CloudResource` references inherit materialized `exposure_tier` values,
while active ECS tasks or Kubernetes workloads without a materialized
`exposure_tier` fail closed as `Ambiguous` (`runtime_reference_exposure_unknown`).
Scoped callers observe only runtime references inside their granted scopes
(references outside granted scopes remain hidden by tenant isolation and
resolve as `UNUSED_IN_RUNTIME`).

## Exported surface

- `Handler`, `Handler.Mount`
- `PostureStore`, `AccountMetadataStore`, `ECRRuntimeReferenceReader`,
  `GraphECRRuntimeReferenceReader`, `NewGraphECRRuntimeReferenceReader`,
  `ErrECRRuntimeReferencesTruncated`
- `CapabilityComputePostureList`, `CapabilityComputePostureSummary`
- `ListResponse`, `SummaryResponse`, `ResourceItem`, `FilterSummary`

## Telemetry

- Spans: `telemetry.SpanQuerySecurityComputePostureList`,
  `telemetry.SpanQuerySecurityComputePostureSummary`, plus the child span
  `security.compute_posture.ecr_runtime_references` on ECR enrichment
- Metrics (meter `eshu/go/internal/query/security/compute/posture`):
  - `eshu_dp_query_security_compute_posture_duration_seconds`
  - `eshu_dp_query_security_compute_posture_errors_total`
  - `eshu_dp_query_security_compute_posture_summary_duration_seconds`
  - `eshu_dp_query_security_compute_posture_summary_errors_total`

## Related docs

- [Cloud posture Postgres stores](../../../storage/postgres/cloudposture/README.md)
- [ECR exposure inheritance](../../../security/exposure/README.md)
