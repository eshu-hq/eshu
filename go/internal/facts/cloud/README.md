# Cloud

## Purpose

`cloud` declares the fact-kind and schema-version constants for evidence
reported by cloud-provider collectors and posture derivations: AWS, Azure,
Cloudflare, GCP, Kubernetes live-cluster observations, Terraform state, and the
derived EC2 instance, RDS instance, S3 bucket, and S3 external-principal-grant
posture facts.

## Ownership boundary

Owns the fact-kind vocabulary and schema-version contract for these cloud
families. Does not own collection (`internal/collector/*`), reducer
projection or graph writes (`internal/reducer/*`, `internal/projector/*`),
or Postgres storage (`internal/storage/postgres`) — those packages consume
the kind and schema-version constants declared here.

## Exported surface

- `FactKinds`/`SchemaVersion` (`FamilyDeclaration`) — canonical provider-neutral
  `cloud.resource`, `cloud.relationship`, `cloud.dns_record`,
  `cloud.tag_observation`, and `cloud.warning` evidence contracts
- `AWSFactKinds`/`AWSSchemaVersion` — resource, relationship, tag, DNS,
  image-reference, security-group-rule, derived IAM permission, derived
  resource-policy permission, warning, service-attempt, and bounded
  finding-anchored CloudTrail activity summary (`aws_cloudtrail_activity_summary`,
  ) evidence
- `AzureFactKinds`/`AzureSchemaVersion` — resource, relationship, tag,
  identity, resource-change, DNS, image-reference, and collection-warning
  evidence
- `CloudflareFactKinds`/`CloudflareSchemaVersion` — zone, DNS record, WAF
  ruleset, edge rule, Zero Trust tunnel, Access application, Logpush job, and
  collection-warning evidence (`cloudflare_resource_materialization`,
  `dns_record_materialization`, and `cloud_inventory_admission` in )
- `GCPFactKinds`/`GCPSchemaVersion` — Cloud Asset Inventory resource,
  collection-warning, relationship, tag, IAM policy observation, DNS
  record, and image-reference evidence
- `KubernetesLiveFactKinds`/`KubernetesLiveSchemaVersion` — pod-template,
  relationship, warning, and namespace evidence observed live in-cluster
- `TerraformStateFactKinds`/`TerraformStateSchemaVersion` — state
  candidate, snapshot, resource, output, module, provider-binding, tag
  observation, and warning evidence
- `EC2InstancePostureFactKinds`/`EC2InstancePostureSchemaVersion`,
  `RDSPostureFactKinds`/`RDSPostureSchemaVersion`,
  `S3BucketPostureFactKinds`/`S3BucketPostureSchemaVersion`,
  `S3ExternalPrincipalGrantFactKinds`/`S3ExternalPrincipalGrantSchemaVersion`
  — single-kind derived posture families
- `SSMHostFactKinds`/`SSMHostSchemaVersion` — the two SSM host inventory
  observation kinds (`aws_ssm_host_application`,
  `aws_ssm_host_platform`, issues); contract-only until the
  satellite emitter and reducer/read surfaces land in sibling leaves
- `SecurityFindingFactKinds`/`SecurityFindingSchemaVersion` — the
  provider-neutral `cloud_security_finding`, `cloud_resource_vulnerability_posture`,
  `cloud_trusted_advisor_check`, and `cloud_trusted_advisor_resource` contracts
  for normalized GuardDuty, Security Hub, Inspector, Config, Health, and Trusted
  Advisor observations

See `doc.go` for the full godoc contract and each file's fact-kind
constants.

## Dependencies

Go standard library only (`slices`). No internal package imports.

## Depended on by

Today: every caller uses the `cloud.<Name>` spelling directly —
`go/internal/facts/schema_version.go`'s `schemaVersionFamilies` table,
`go/tools/cmd/capability-inventory/surfaces.go`,
`go/tools/cmd/fact-kind-registry/main.go`, and all collector, reducer,
projector, storage, query, and mcp callers. The transitional
`facts.<Name>` compat surface (`compat_cloud.go`,
`compat_cloud_posture.go`) was retired once the last caller
moved: the posture forwarders, the gcp stanza, the small-AWS entries
(`AWSFactKinds` plus the DNSRecord, ImageReference,
ResourcePolicyPermission, SecurityGroupRule, and TagObservation kinds),
the `AWSResource` / `AWSRelationship` entries, and finally the
IAMPermission / Warning kinds plus `AWSSchemaVersion` (batch 5d, which
deleted `compat_cloud.go` itself). No `facts.<Name>` spelling remains
for any name this package owns.

## Telemetry

None. This package emits no metrics, spans, or logs; it declares constants
and pure lookups only.

## Gotchas / invariants

- No exported identifier stutters the package name (`cloud.AWSFactKinds`,
  not `cloud.CloudAWSFactKinds`); none needed renaming in this move.
- `<Family>FactKinds()` returns a fresh copy (`slices.Clone`) on every
  call; never rely on it returning the package-level backing slice.
- Every kind in this package is schema-version admitted: adding a kind
  requires a matching schema-version constant, a
  `specs/fact-kind-registry.v1.yaml` entry, and a `schemaVersionFamilies`
  row in the facts root once it is wired to reference this package.
- **Satellite rollout order for new core-owned kinds**: Deploy
  **core -> producer grants -> collector** (for example when introducing
  `aws_service_attempt` under ). `Manifest.validateFactFamilies`
  rejects ungranted core-owned fact kinds fail-closed, so core must declare
  the kind and producer grants must admit it before the satellite collector
  publishes a manifest or emits the kind.

## Related docs

- `docs/public/reference/fact-schema-versioning.md`
- `docs/public/reference/fact-envelope-reference.md`
