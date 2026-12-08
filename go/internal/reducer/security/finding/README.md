# Cloud Security Finding Materialization

`reducer/security/finding` implements `DomainCloudSecurityFindingMaterialization`,
binding `cloud_security_finding` facts (`fact_bindings.go`) into normalized
`:CloudSecurityFinding` graph nodes and verified `:AFFECTS` resource edges.

## Contracts

- **Strict Decode & Quarantine**: Every `cloud_security_finding` envelope
  decodes through `schemadecode.DecodeCloudSecurityFinding`. Invalid payloads
  quarantine with `input_invalid` without poisoning valid findings.
- **Cross-Source Deduplication & Tenant Isolation**: `ComputeUID` shares UIDs
  across AWS feeds (`aws:<account>:<region>` + `dedup_key`) so GuardDuty direct
  and Security Hub ASFF coalesce onto one `:CloudSecurityFinding` node, while
  distinct non-AWS tenant scopes keep isolated UIDs.
- **Correlation Truth**: `resolveSingleAffectedResource` matches existing
  `:CloudResource` nodes by exact ARN, UID, or unambiguous resource ID within
  the same account and scope partition, refusing cross-account/cross-scope/ambiguous
  anchors and never creating placeholder nodes.
- **Per-Source Lifecycle Retraction**: `ARCHIVED` and absent findings are
  retracted strictly within their `(scope_id, source_service)` pair so other
  finding feeds remain untouched.

## Telemetry

Emits root span `telemetry.SpanReducerCloudSecurityFindingMaterialization`,
`FactDecode` quarantine metrics via `factdecode.RecordQuarantinedFacts`, and
structured completion logging.
