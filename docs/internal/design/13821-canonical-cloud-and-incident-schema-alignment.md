# Canonical Cloud And Incident-Routing Schema Alignment (#13821)

This design record defines the P0/P1 canonical fact-schema convergence for cloud
and incident-routing collectors, the dual-emission deprecation contract, the
boundary preserving tool-native families, and the P2 schema-alignment plan for
container image references, IAM, and cloud security posture.

## Scope And Motivation

An audit of all 23 collector manifests against
`specs/fact-kind-registry.v1.yaml` showed that `observability.*`, `ci.*`,
`incident.*`, `work_item.*`, `sbom.*`, `attestation.*`, `oci_registry.*`,
`package_registry.*`, `security_alert.*`, and `vulnerability.*` are already
provider-neutral, whereas core cloud and incident-routing kinds remained
vendor-prefixed (`aws_*`, `azure_*`, `gcp_*`, `cloudflare_*`,
`incident_routing.observed_pagerduty_*`). Vendor prefixes forced duplicated
`correlation-pack/v1` YAML packs (such as the former AWS-specific
`aws_cloud_runtime_drift` pack beside `multi_cloud_runtime_drift.yaml`) and
prevented new incident providers from sharing routing packs.

In addition, 12 emitted kinds were absent from `specs/fact-kind-registry.v1.yaml`:

- **9 `git` kinds** (`content`, `content_entity`, `shared_followup`, and the 6
  `code_*` dataflow kinds) are reconciled in core:
  - `content`, `content_entity`, and `shared_followup` are registered under the
    admission-exempt `code` family (`go/internal/facts/legacy_git_kinds.go`)
    with `internal_exempt` payload-schema dispositions and verified
    `contract.Bind` declarations across consuming reducers for `content_entity`.
  - `code_dataflow_scanned`, `code_dataflow_function`, `code_taint_evidence`,
    `code_interproc_evidence`, `code_function_summary`, and
    `code_function_source` are registered under the schema-versioned (`1.0.0`)
    `code_dataflow` family (`go/internal/facts/code/dataflow.go`), backed by
    existing JSON Schemas in `eshu-sdk/factschema` and verified `contract.Bind`
    declarations in `go/internal/reducer/code/function/summary` and
    `go/internal/reducer/code/taint`.
- **3 `aws-cloud` scaffold kinds** (`dev.eshu.collector.aws-cloud.{snapshot,record,warning}`)
  are intentionally **not** registered in core. Live paths and conformance
  fixtures in `eshu-collector-aws-cloud` default to `TypedOnly: true` and drop
  the scaffold kinds from the collector contract and manifest.

## P0 Canonical `cloud.*` Family (`factschema/v0.5.0`)

Published under `github.com/eshu-hq/eshu-sdk/factschema/cloud/v1` and
registered in core under `go/internal/facts/cloud/cloud.go` (`ID: "cloud"`,
schema version `1.0.0`, `cloud_infra` partition):

| Canonical kind | Replaces / converges | Redaction & polymorphism |
| --- | --- | --- |
| `cloud.resource` | `aws_resource`, `azure_cloud_resource`, `gcp_cloud_resource`, Cloudflare resources | Polymorphic `Attributes` remainder; carries required `provider`, `account_id`, `resource_id`, `resource_type` plus optional `region`, `normalized_resource_id`, `arn`, `name`, `state`, `service_kind`, `tags`, `correlation_anchors`. |
| `cloud.relationship` | `aws_relationship`, `azure_cloud_relationship`, `gcp_cloud_relationship` | Polymorphic `Attributes` remainder; carries required `provider`, `relationship_type`, `source_resource_id`, `target_resource_id` plus optional normalized IDs and `support_state`. |
| `cloud.dns_record` | `aws_dns_record`, `azure_dns_record`, `gcp_dns_record`, `cloudflare_dns_record` | Closed schema; decoder requires at least one of `record_name` or `record_name_fingerprint` so redacted providers never collapse identity. |
| `cloud.tag_observation` | `aws_tag_observation`, `azure_tag_observation`, `gcp_tag_observation` | Closed redaction-safe schema carrying `tag_value_fingerprints` only, never raw tag values. |
| `cloud.warning` | `aws_warning`, `azure_collection_warning`, `gcp_collection_warning`, `cloudflare_collection_warning` | Closed schema carrying required `provider`, `warning_kind`, `outcome` plus optional `account_id`, `region`, `zone_id`, `service_kind`, `error_class`, `retryable`, `hidden_count`. |

## P1 Vendor-Neutral `incident_routing.observed_*` Kinds (`factschema/v0.5.0`)

Published under `github.com/eshu-hq/eshu-sdk/factschema/incident/v1` and
registered in `go/internal/facts/incident/routing.go` (`ID: "incident_routing"`,
schema version `1.0.0`, `operations` partition) alongside all existing
`incident_routing.observed_pagerduty_*` kinds:

- `incident_routing.observed_service`
- `incident_routing.observed_integration`
- `incident_routing.observed_escalation_policy`
- `incident_routing.observed_schedule`
- `incident_routing.observed_service_dependency`

`incident_routing.coverage_warning` is already vendor-neutral and remains
unchanged. `go/internal/reducer/incident` and
`go/internal/reducer/incident/readmodel` accept both legacy
`observed_pagerduty_*` and vendor-neutral `observed_*` kinds and deduplicate
dual-emitted mirrors by canonical `(provider, entity_id)` so dual emission
converges idempotently with zero false ambiguity.

## Preserved Tool-Native Families

Convergence stops at shared domain abstractions. Tool-native families with
distinct control-plane semantics stay explicitly domain-specific and are **not**
folded into `cloud.*`:

- `kubernetes_live.*` (cluster runtime object graph, pod templates, GitOps apps)
- `terraform_state.*` (IaC state snapshots, module addresses, backend bindings)
- `vault_*` (HashiCorp Vault mounts, auth roles, ACL policies, KV metadata)
- `cloudflare_{zone,waf_ruleset,edge_rule,zero_trust_tunnel,access_app,logpush_job}`
  (edge security and zero-trust posture specific to Cloudflare)

## Unified Multi-Cloud Runtime Drift Pack

The former AWS-only `aws_cloud_runtime_drift` pack under
`go/internal/correlation/rules/packs/` is retired in favor of one unified
`go/internal/correlation/rules/packs/multi_cloud_runtime_drift.yaml` pack across
AWS, GCP, and Azure:

- `multi_cloud_runtime_drift.yaml` carries the `finding_axis`-aware `group_by`
  (`stable_id(multi_cloud_runtime_drift_group, [key, coalesce(left.attributes.finding_axis, "runtime_drift")])`)
  so AWS `launch_template_ami_regression` findings and generic `runtime_drift`
  findings on the same ARN never collide while preserving identical grouping for
  GCP and Azure rows.
- AWS drift candidates (`go/internal/correlation/drift/cloudruntime`) emit
  `aws_cloud_resource_arn` (plus canonical `cloud_resource_uid` on Launch
  Template findings when populated) while `engine.go` evaluates both via
  `any_of` in `multi_cloud_runtime_drift.yaml`, maps `correlation_key` to
  `cloud_resource_uid` for grouping, and preserves
  `AWSCloudRuntimeDriftPackName` on existing AWS metrics and logs.

## Dual-Emission Cutover And Deprecation Timeline

All changes obey the Contract System v1 rollout order
(`core -> producer grants -> collector dual-emission -> reducer cutover -> legacy retirement`)
and semver compatibility rules (no breaking removal inside `v0.x`/`v1.x` minor
releases):

1. **Phase 1 — Core & SDK registration (this change, `factschema/v0.5.0`)**:
   - Core registers `cloud.*` and `incident_routing.observed_*` in
     `specs/fact-kind-registry.v1.yaml`, `schema_version.go`, `domain_family.go`,
     and Postgres `fact_domain_family(text)` (migration `034`).
   - Incident reducers accept both legacy and vendor-neutral
     `incident_routing.observed_*` facts with idempotent dual-emission
     deduplication.
2. **Phase 2 — Producer grants & collector dual-emission (parallel collector PRs)**:
   - Collectors (`aws-cloud`, `azure-cloud`, `gcp-cloud`, `cloudflare`,
     `pagerduty`) bump to `factschema/v0.5.0` and dual-emit canonical
     `cloud.*` / `incident_routing.observed_*` facts alongside legacy kinds
     using distinct canonical `stable_fact_key` prefixes.
   - Zero breaking change for older core deployments until grants are enabled.
3. **Phase 3 — Cloud reducer cutover**:
   - `go/internal/reducer/cloud` and `go/internal/reducer/cloud/dns` consume
     `cloud.{resource,relationship,dns_record}` alongside legacy kinds with
     canonical `cloud_resource_uid` / DNS key deduplication, clearing the P0
     `unconsumed` dispositions in `go/internal/facts/cloud/cloud.go` as each
     reducer binds.
4. **Phase 4 — Legacy deprecation & major removal**:
   - Once one full minor release cycle completes with all five collectors
     dual-emitting and all reducers reading canonical kinds with zero golden
     graph diff, stamp `DeprecatedIn` on the legacy vendor-prefixed kinds in
     `specs/fact-kind-registry.v1.yaml`.
   - Remove legacy vendor-prefixed kinds only at the next major contract boundary
     (`RemovedIn: "2.0.0"`) with explicit release notes.

## P2 Schema-Alignment Plan

The following three domains carry provider-specific nuance that would risk
lossy flattening if rushed into P0/P1. Each gets its own typed schema PR after
P0/P1 dual-emission stabilizes:

### 1. `cloud.image_reference` (Split Registry Artifact Refs From Workload Refs)

Today `aws_image_reference`, `azure_image_reference`, and `gcp_image_reference`
conflate two different concepts:

- **OCI registry catalog metadata** (for example ECR repository/tag/digest
  listings currently emitted as `aws_image_reference`): belongs in the already
  converged `oci_registry.*` family (`oci_registry.repository`,
  `oci_registry.image_manifest`, `oci_registry.image_tag_observation`).
- **Workload-to-image runtime bindings** (an ECS task definition, Lambda
  container image, AKS/Container Apps/App Service workload, or Cloud Run/GKE
  workload referencing an image digest or tag): converges onto a canonical
  `cloud.image_reference` kind carrying required `provider`, `account_id`,
  `workload_resource_id`, `workload_resource_type`, and normalized OCI image
  fields (`registry`, `repository`, `digest`, optional `tag`,
  `container_name_fingerprint`).

Action plan:
- Move ECR catalog observations from `aws_image_reference` onto `oci_registry.*`
  (or `eshu-collector-oci-registry`).
- Publish `cloud/v1.ImageReference` (`cloud.image_reference`) for runtime
  workload-to-image observations across AWS, Azure, and GCP, then unify
  `go/internal/reducer/container/image/identity` decoders onto it.

### 2. `iam.{principal,trust_policy,permission_policy}`

Today identity and authorization evidence is split across `aws_iam_*` (8 kinds),
`gcp_iam_*` (4 kinds), and `azure_identity_observation` (1 kind), and spans two
Postgres partitions (`identity_secrets` for AWS/GCP IAM vs `cloud_infra` for
`azure_identity_observation`).

Action plan:
- Define a dedicated `iam` family (routed to the `identity_secrets` partition)
  with three provider-neutral core kinds:
  - `iam.principal` (unifying `aws_iam_principal`, `gcp_iam_principal`, and
    managed-identity principal rows from `azure_identity_observation`; required
    `provider`, `account_id`, `principal_id`, `principal_type`, redaction-safe
    fingerprints where required by provider policy).
  - `iam.trust_policy` (unifying `aws_iam_trust_policy`, `gcp_iam_trust_policy`,
    and federated workload-identity trust bindings; metadata-only, never raw
    policy JSON or condition values).
  - `iam.permission_policy` (unifying `aws_iam_permission_policy`,
    `aws_iam_permission`, `gcp_iam_permission_policy`,
    `gcp_iam_policy_observation`, and Azure RBAC role assignments; normalized
    effect/action/resource/condition-key summaries only).
- Keep provider-native edge-case kinds (`aws_iam_access_analyzer_finding`,
  `aws_iam_permission_boundary`, `eks_irsa_annotation`,
  `eks_pod_identity_association`, `k8s_gcp_workload_identity_binding`) explicit
  where semantics are unique to a control plane.

### 3. `cloud.posture`

Today resource-level security posture is split across single-kind AWS posture
families (`ec2_instance_posture`, `rds_instance_posture`, `s3_bucket_posture`,
`s3_external_principal_grant`, `aws_security_group_rule`,
`aws_resource_policy_permission`) without equivalent typed posture shapes for
Azure or GCP storage, compute, and database services.

Action plan:
- Introduce `cloud.posture` (`cloud/v1.PostureObservation`) carrying required
  `provider`, `account_id`, `resource_id`, `resource_type`, `posture_category`
  (bounded enum: `storage`, `compute`, `database`, `network`, `identity_grant`),
  and bounded typed boolean/enum posture controls (public access, encryption at
  rest, KMS key reference, logging target, network exposure), preserving the
  existing private-data boundary (never raw bucket/resource policy JSON, object
  keys, or data-plane payloads).
- Keep `cloud_security_finding` (already provider-neutral) for provider-scored
  alerts (GuardDuty, Security Hub, Defender, SCC) and reserve `cloud.posture`
  for structural configuration observations consumed by exposure and compliance
  correlation packs.
