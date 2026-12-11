# Cloud Security Finding, Vulnerability Posture & Trusted Advisor Materialization

`reducer/security/finding` implements `DomainCloudSecurityFindingMaterialization`,
binding `cloud_security_finding`, `cloud_resource_vulnerability_posture`,
`cloud_trusted_advisor_check`, `cloud_trusted_advisor_resource`, security
control-plane `aws_resource`, and `aws_warning` facts (`fact_bindings.go`) into
normalized `:CloudSecurityFinding`, `:ResourceVulnerabilityPosture`, and
`:TrustedAdvisorCheck` graph nodes, verified `:AFFECTS` resource and
`:ContainerImage` digest edges, and `cloudposture` Postgres read models.

## Contracts

- **Strict Decode & Quarantine**: Every fact envelope decodes through
  `schemadecode.DecodeCloudSecurityFinding`,
  `DecodeCloudResourceVulnerabilityPosture`, `DecodeCloudTrustedAdvisorCheck`,
  `DecodeCloudTrustedAdvisorResource`, `DecodeAWSResource`, or
  `DecodeAWSWarning`. Invalid payloads quarantine with `input_invalid` without
  poisoning valid records (an undecodable control-plane `aws_resource` is only
  WARN-logged).
- **Retraction Coverage**: On an unsliced scope, a source service's findings
  retract when the generation covers it: finding or posture facts, a
  control-plane resource, or a live `aws_warning` naming guardduty, securityhub,
  or inspector2 (`inspector` counts as inspector2). An empty generation retracts
  every listed service, and a finding-service slice retracts its own service
  whenever the pass runs. A warning covers its service whatever its
  `warning_kind`, `error_class`, or effect, because the collector attempted the
  service in this generation, so its records in the generation are its whole
  answer. Records it did commit (a truncation or partial-unavailability warning
  can sit beside them), including rows the collector host carried forward after
  a transient failure, stay active. An inspector2
  warning also covers vulnerability postures. A covering warning makes the
  generation non-empty, so services nothing names keep their findings; the
  finding store is complete only when all three core services are covered. On a
  service-sliced scope only the slice's own warning counts. An undecodable or
  tombstoned warning covers nothing, and a finding-service warning for another
  account is quarantined with `input_invalid` and covers nothing.
- **Cross-Source Deduplication & Tenant Isolation**: `ComputeUID` shares finding
  UIDs across AWS feeds (`aws:<account>:<region>` + `dedup_key`) so GuardDuty
  direct and Security Hub ASFF coalesce onto one `:CloudSecurityFinding` node,
  while `ComputePostureUID` keys `:ResourceVulnerabilityPosture` by
  `(scope_id, provider, source_service, account_id, region, resource_type, resource_id)`.
  Trusted Advisor checks coalesce canonically by `dedup_key` and link
  `canonical_finding_uid` when matching a Security Hub finding without
  duplicating rows.
- **Correlation Truth (No Placeholders)**: `:CloudResource` targets resolve by
  exact ARN, UID, or unambiguous resource ID within the same account and scope
  partition; `:ContainerImage` targets resolve strictly by exact `sha256:`
  `image_digest` (disambiguated by `repository_name` when multiple images share
  a digest, failing closed on ambiguity and never fabricating placeholder nodes).
- **Per-Source Lifecycle Retraction & Detector Preservation**: `ARCHIVED` and
  absent findings retract strictly within their `(scope_id, source_service)`
  pair, while detector-level `archived_finding_count` and sorted
  `archived_counts_by_type` from `aws_guardduty_detector` facts persist on the
  detector `:CloudResource` node across zero-finding retractions.
- **Postgres Read Models**: When wired on `Handler`, persists posture,
  immutable daily snapshots, findings, Trusted Advisor checks/resources, and
  classified AWS Organizations account metadata (`ClassifyAccountEnvironment`)
  to `cloudposture` stores.

## Telemetry

Emits root span `telemetry.SpanReducerCloudSecurityFindingMaterialization`,
`FactDecode` quarantine metrics via `factdecode.RecordQuarantinedFacts`, and
structured completion logging. Each retracted source service logs one
`cloud security finding source retracted` record with `source_service`,
`coverage_reason` (`facts`, `control_plane`, `warning`, `slice`,
`empty_generation`), and `active_findings`; a `warning` record also names the
`warning_kind` and `error_class`. The span carries `warning_observed_services`
when a warning covered a service.
