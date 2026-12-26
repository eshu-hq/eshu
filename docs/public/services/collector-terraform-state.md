# Terraform State Collector

Use this page for the Terraform-state collector boundary, configuration,
redaction, metrics, and failure triage.

Terraform-state collection runs from its extracted satellite
(`eshu-hq/eshu-collector-terraform-state`): a claim-driven worker that reads exact
Terraform state snapshots, redacts sensitive values during parsing, and commits
typed facts through the ingestion boundary. It does not decide what work exists
and it does not write graph truth.

| Runtime | Value |
| --- | --- |
| Binary | `/usr/local/bin/collector` in the satellite image (`ghcr.io/eshu-hq/eshu-collector-terraform-state`) |
| Kubernetes shape | component-extension activation (seeded); legacy optional `Deployment` chart template kept |
| Command package | `eshu-hq/eshu-collector-terraform-state` (extracted; in-tree `go/cmd/collector-terraform-state/` removed) |
| Parser package | satellite `eshu-hq/eshu-collector-terraform-state` |
| Claim adapter | satellite `eshu-hq/eshu-collector-terraform-state` |

## Workflow

```text
ESHU_COLLECTOR_INSTANCES_JSON
  -> select terraform_state instance
  -> claim workflow item
  -> resolve exact local or S3 state candidate
  -> open approved source
  -> stream and redact Terraform state
  -> commit terraform_state_* facts
  -> heartbeat/release claim
```

Raw Terraform state bytes stay inside the source reader and parser window.
Only redacted facts and warning records cross the persistence boundary.

## Ownership Boundaries

| Layer | Owns |
| --- | --- |
| Workflow coordinator | Collector instance reconciliation and claimable work creation. |
| `eshu-collector-terraform-state` satellite | Runtime config, AWS credential routing, S3 adapters, service loop wiring (extracted from the former in-tree command). |
| `tfstateruntime` | Claim-to-candidate matching, source open, snapshot identity, parser handoff. |
| `terraformstate` package | Discovery primitives, exact source contracts, streaming parse, redaction, fact envelopes. |

Reducers and query surfaces decide what becomes graph truth.

## Safety Rules

- Multiple replicas are safe because claims are coordinated through Postgres.
- Each claim reads one exact state source sequentially.
- Do not read unapproved repo-local `.tfstate` files.
- Do not scan S3 buckets; S3 reads require exact bucket, key, and region.
- Do not emit raw bucket names, object keys, local paths, secret values, or full
  Terraform state locators in facts, metric labels, or routine logs.
- Treat DynamoDB lock metadata as observation only, not a consistency decision.
- Ambiguous target scopes fail before a source is opened.

## Evidence Emitted

The collector emits reported `terraform_state_snapshot`,
`terraform_state_resource`, `terraform_state_output`,
`terraform_state_module`, `terraform_state_provider_binding`,
`terraform_state_tag_observation`, and `terraform_state_warning` facts.
Repository ingestion may also emit Git-scoped `terraform_state_warning` facts
for unresolved Terraform backend expressions before any state source is opened.
Those warnings are discovery evidence only: they keep the unresolved source
visible in status while preserving the exact-candidate requirement for
Terraform-state reads.

## Configuration

The extracted satellite (`eshu-hq/eshu-collector-terraform-state`) resolves
state sources, redaction, and claim behavior through its activation config
(see the satellite repo's `config.example.yaml`), not through in-tree process
environment. It reads S3 with ambient workload credentials only (IRSA web
identity, then the process environment triple); no credential key exists in
config.

| Setting | Purpose |
| --- | --- |
| Satellite redaction key | Deployment-scoped key for deterministic redaction markers. |
| Redaction ruleset version | Non-empty redaction rule-set version; blank values fail startup. |

Claim polling, lease TTL, heartbeat, source size caps, sensitive-key
overrides, and the provider-schema bundle directory are satellite activation
settings. (`ESHU_TERRAFORM_SCHEMA_DIR` remains a live in-tree input for the
core schema loader used in local schema development.)

### Instance Shape

The selected instance must be enabled, claimable, and use
`collector_kind="terraform_state"`. Required target-scope fields:

| Field | Rule |
| --- | --- |
| `target_scope_id` | Unique scope ID used by discovery candidates and claims. |
| `provider` | Currently `aws`. |
| `deployment_mode` | `central` requires `central_assume_role`; `account_local` requires `local_workload_identity`. |
| `credential_mode` | `central_assume_role` or `local_workload_identity`. |
| `allowed_regions` | Concrete regions allowed for S3 reads. |
| `allowed_backends` | `s3`, `local`, or both. |

`central_assume_role` requires `role_arn` and `external_id`.
`local_workload_identity` rejects both. The legacy top-level `aws.role_arn`
field still works for one AWS identity, but it cannot be mixed with
`target_scopes`.

### Discovery Rules

- `discovery.seeds` names exact local files or exact S3 bucket/key/region
  tuples.
- `discovery.local_repos` waits for repo-scoped Git generation readiness.
- `discovery.backend_filters` reads indexed Git facts for exact backend
  declarations. It never lists S3 bucket contents. S3 filters may include
  `key` to select one exact object; this is recommended for release and
  all-collector proofs so stale same-bucket backend declarations do not become
  configured targets.
- `discovery.local_state_candidates` must approve each exact `repo_id` and
  repo-relative path before a Git-observed `.tfstate` file is opened.

Dynamic backend expressions, workspace prefixes, non-S3 cloud backends,
prefix-only S3 keys, and unapproved local paths are not candidates. `graph=true`
without `local_repos` or `backend_filters` must not become a whole-database
scan.

### Redaction And Schemas

Redaction key and rule-set version are mandatory. The parser fails closed:

- sensitive outputs and sensitive leaf keys are redacted
- unknown provider-schema scalars are redacted
- unknown composites are dropped and counted
- schema-known composites are captured by the streaming nested walker
- schema-known sensitive composites, including Lambda environment blocks, are
  intentionally skipped with `reason=known_sensitive_key`
- provider shapes without packaged schema proof, including
  `cloudinit_config.part`, remain unsupported with `reason=schema_unknown`
- tag keys and values still pass through classification

`ESHU_TERRAFORM_SCHEMA_DIR` can override the packaged provider-schema bundle.
When the resolver cannot cover a resource type, the conservative
unknown-schema path stays active.

### DynamoDB Lock Metadata

For S3 backends that use Terraform's DynamoDB lock table, set `dynamodb_table`
on the exact S3 seed or let graph discovery read the literal backend block.
Legacy top-level `aws.dynamodb_table` is accepted as a fallback, but
backend-specific values win.

DynamoDB reads are observational. `GetItem` failures emit warning evidence and
do not decide whether the state body is current.

## Operations And Telemetry

### Dashboard Starting Points

| Question | Start with |
| --- | --- |
| Are claims waiting? | `eshu_dp_tfstate_claim_wait_seconds` |
| Are candidates resolving? | `eshu_dp_tfstate_discovery_candidates_total{source}` |
| Are snapshots observed? | `eshu_dp_tfstate_snapshots_observed_total{backend_kind,result}` |
| How large are state sources? | `eshu_dp_tfstate_snapshot_bytes` |
| Is parsing slow? | `eshu_dp_tfstate_parse_duration_seconds` |
| Are facts emitted? | `eshu_dp_tfstate_resources_emitted_total`, `eshu_dp_tfstate_outputs_emitted_total`, `eshu_dp_tfstate_modules_emitted_total` |
| Which warnings fire? | `eshu_dp_tfstate_warnings_emitted_total{warning_kind}` |
| Is redaction changing? | `eshu_dp_tfstate_redactions_applied_total{reason}` |
| Are S3 conditionals working? | `eshu_dp_tfstate_s3_conditional_get_not_modified_total` |
| Is provider-schema coverage loaded? | `eshu_dp_tfstate_schema_resolver_entries` |

Bucket names, S3 keys, absolute paths, work-item IDs, and raw state locators are
excluded from metric labels. Use safe locator hashes, traces, and structured
logs for one-source investigations.

### Admin Status And Spans

The runtime exposes `/healthz`, `/readyz`, `/metrics`, and
`/admin/status?format=json`.

Terraform-state instances appear in `collector_instances`. Snapshot status is
keyed by safe locator hash and includes recent lineage, serial, generation, and
warning data. Recent warnings are capped at 50 rows per safe locator hash;
Postgres remains the source of truth for full history.

For release validation, use `GET /api/v0/status/index` or
`GET /api/v0/index-status` and read
`terraform_state.last_serials[]` with `terraform_state.warning_summary[]`. The
remote E2E verifier reports configured targets, attempted reads, successful
snapshots, and missing states from those bounded status rows. Each warning
summary row reports `warning_kind`, `reason`, `scope_class`, `severity`,
`actionability`, and `count`. Treat `state_missing` as incomplete evidence
unless a known partial run explicitly allows missing states; keep the default
zero threshold for all-collector release gates. Unsupported composites point to
provider-schema support, while sensitive skips and accepted tag-map
normalization rows do not mark the collector failed.

Use `terraform_state.recent_warnings[]` when a summary row needs source-level
triage. State-missing rows include a public-safe `source_handle`,
`safe_locator_hash`, source class, reason, severity, and actionability; they
do not include raw bucket names, object keys, account IDs, or local paths.

Trace spans: `tfstate.collector.claim.process`, `tfstate.discovery.resolve`,
`tfstate.source.open`, `tfstate.parser.stream`, `tfstate.fact.emit_batch`, and
`tfstate.coordinator.complete`.

### Failure Triage

| Symptom | First check |
| --- | --- |
| No candidates resolved | `ESHU_COLLECTOR_INSTANCES_JSON`, workflow coordinator status, discovery candidate metric. |
| S3 access denied | Target trust policy, external ID, bucket policy, allowed region, `tfstate.source.open` span. |
| Missing S3 object | Stale backend declaration or deleted exact seed; inspect warning facts. |
| DynamoDB warning | `dynamodb:GetItem`, table name, or removed lock table. |
| Oversize state | Satellite source size limit and snapshot size histogram. |
| Conditional GET never short-circuits | Prior snapshot ETag metadata and conditional-read metric. |
| Redaction surge | Provider-schema coverage and redaction reason metric. |

Fix discovery and credential scope before raising worker counts or widening IAM.
Confirm facts reached Postgres before debugging reducer or query surfaces.

## Related Docs

- [Collector Runtime Services](../deployment/service-runtimes.md#collector-control-plane-and-satellite-matrix)
- [Collector Environment](../reference/environment-variables.md#subsystem-contracts)
- [Collector Authoring](../guides/collector-authoring.md)
- [Collector And Reducer Readiness](../reference/collector-reducer-readiness.md)
- [Ingestion And Collector Metrics](../reference/telemetry/metrics-ingestion-collectors.md)
- [Runtime Admin API](../reference/health-readiness.md#mounted-runtime-admin-endpoints)
