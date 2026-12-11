# Cloud Security Finding, Vulnerability Posture & Trusted Advisor Materialization

`reducer/security/finding` implements `DomainCloudSecurityFindingMaterialization`,
binding `cloud_security_finding`, `cloud_resource_vulnerability_posture`,
`cloud_trusted_advisor_check`, `cloud_trusted_advisor_resource`
(`fact_bindings.go`), and security control-plane `aws_resource` facts into
normalized `:CloudSecurityFinding`, `:ResourceVulnerabilityPosture`, and
`:TrustedAdvisorCheck` graph nodes, verified `:AFFECTS` resource and
`:ContainerImage` digest edges, and `cloudposture` Postgres read models.

## Contracts

- **Strict Decode & Quarantine**: Every fact envelope decodes through
  `schemadecode.DecodeCloudSecurityFinding`,
  `DecodeCloudResourceVulnerabilityPosture`, `DecodeCloudTrustedAdvisorCheck`,
  `DecodeCloudTrustedAdvisorResource`, or `DecodeAWSResource`. Invalid payloads
  quarantine with `input_invalid` without poisoning valid records.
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
structured completion logging.
