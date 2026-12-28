# AWS Cloud Collector

Use this page for the AWS collector's runtime boundary, operator path, target
scopes, credentials, IAM guardrails, redaction, and transient failure handling.
Scanner coverage and data boundaries live in
[AWS Collector Scanner Coverage](collector-aws-cloud-scanners.md).

AWS cloud collection runs from its extracted satellite
(`eshu-hq/eshu-collector-aws-cloud`): a claim-driven worker for AWS
control-plane metadata. It claims coordinator-created
`(account_id, region, service_kind)` work, checks the selected collector
instance, obtains claim-scoped credentials, runs one metadata-only scanner,
records scanner status, and commits reported facts through the ingestion
boundary. It does not schedule AWS work, mutate AWS resources, write graph
truth, or infer service ownership.

| Runtime | Value |
| --- | --- |
| Binary | `/usr/local/bin/collector` in the satellite image (`ghcr.io/eshu-hq/eshu-collector-aws-cloud`) |
| Kubernetes shape | component-extension activation (seeded); legacy optional `Deployment` chart template kept |
| Command & scanner repository | `eshu-hq/eshu-collector-aws-cloud` (extracted satellite; in-tree `go/cmd/collector-aws-cloud/` and `go/internal/collector/awscloud/` removed) |

## Operator Path

1. Run the workflow coordinator in active claim mode.
2. Configure one enabled `aws` collector instance with `claims_enabled=true`.
3. Use exact target scopes: 12-digit account, concrete regions, concrete
   service kinds, per-account concurrency, and one credential mode.
4. Provide the satellite redaction key through activation config when any
   target scope enables Batch, CloudWatch, CodeBuild, Cognito, ECS, Lambda,
   Security Hub, Organizations, or IAM Identity Center (`ssoadmin`).
5. Check `/healthz`, `/readyz`, `/metrics`, and `/admin/status?format=json`.
6. Confirm scanner status and commit status before debugging reducer or query
   results.

```mermaid
flowchart LR
  subgraph Control["Claim & Scope Check"]
    Coord["Workflow Coordinator\n(account, region, service)"] --> Claim["AWS Collector Satellite\nauthorize target scope"]
  end
  subgraph Auth["Read-Only Provider Boundary"]
    IAM["Ambient Workload Identity\n(IRSA / Instance Role)"] --> Scan["Metadata-Only AWS Scanner\nread-only APIs"]
  end
  subgraph Storage["Eshu Facts Boundary (No Graph Write)"]
    Redact["Redaction Filter\nstrip secrets & tokens"] --> PG[("PostgreSQL\nreported facts + status")]
  end
  Claim --> IAM
  Scan --> Redact
```

Facts are reported evidence. Reducer domains decide whether AWS observations
become drift, ownership, deployment, or graph truth.

## Configuration, Scopes, And Credentials

The extracted satellite resolves credentials, target scopes, and redaction
through its activation config (see the satellite repo's `config.example.yaml`),
not through in-tree process environment. It collects with ambient workload
credentials only (IRSA, container, or instance role); no credential key exists
in config. Claim polling, lease TTL, and heartbeat are satellite activation
settings (heartbeat must stay below the lease TTL).

### Target Scopes And `host.scope.id` Service Slices

Each scope must name a 12-digit `account_id`, concrete `allowed_regions`,
concrete `allowed_services` from
[AWS Collector Scanner Coverage](collector-aws-cloud-scanners.md), and one
credential mode. Wildcard regions and services are rejected.
`max_concurrent_claims=0` or unset means one active claim per account; positive
values raise the collector-side per-account limit.

Each active claiming AWS activation declares a `host.scope.id` matching either:

- single-activation regional scope: `aws:<12-digit-account>:<region>`
- service-sliced activation scope: `aws:<12-digit-account>:<region>:<slice>`,
  where `<slice>` matches `[a-z0-9-]+`

The workflow coordinator validates these scope IDs fail-closed at startup:
invalid grammar or duplicate `host.scope.id` across active claiming activations
fails startup so sibling activations cannot supersede each other's generations.
When splitting one account and region across sibling activations, assign
distinct 4-part scope IDs and disjoint `allowed_services` lists.

The cloud security finding pass reads the slice label:

- Dedicated slices (`guardduty`, `securityhub`, `inspector2`/`inspector`,
  `config`, `health`, `trustedadvisor`, `organizations`/`org`) dedicate a scope
  to that single service. Startup fails if a dedicated slice's
  `target_scopes[].allowed_services` includes any other service or if
  `target_scopes` is missing or unreadable. If findings for another service
  reach a dedicated scope anyway, the graph and Postgres finding store retract
  only the same source services.
- Any other slice label (such as `core` or `security`) marks a multi-service
  shard that retracts and prunes only what its own scope ID wrote, never a
  sibling shard's findings. A service removed from the shard's `allowed_services`
  retracts on the shard's next finding-retracting pass. Generations with only
  non-finding security evidence (such as Trusted Advisor checks or
  Organizations accounts) or no security evidence at all keep a silent
  service's findings.

### Credential Modes

| Mode | Required | Rejected |
| --- | --- | --- |
| `central_assume_role` | `role_arn`, `external_id`; role ARN account must match `account_id` | static access keys |
| `local_workload_identity` | local AWS SDK chain | `role_arn`, `external_id`, static access keys |

Static access-key fields are rejected during configuration parsing.

### Helm Notes

Helm renders collector instances, instance selector, owner ID, Postgres env,
OTEL env, probes, metrics Service, optional `ServiceMonitor`, NetworkPolicy,
and PodDisruptionBudget. Use `awsCloudCollector.serviceAccount.create=true` for
IRSA so AWS permissions do not attach to API, reducer, ingester, or other pods
in the same release.

## IAM And Redaction Guardrails

Keep permissions read-only and service-scoped. Grant only metadata `List*`,
`Describe*`, and safe `Get*` calls required by enabled scanners. Never grant
mutation APIs or data-plane reads for secret values, SSM parameter values, SQS
messages, DynamoDB items, log events, API execution payloads, S3 object
contents, database contents, Lambda packages, credential/token material, or raw
AWS error payloads.

The satellite redaction key produces deterministic HMAC markers (not stored in
facts) and is required at startup when any scope enables Batch (container env
values), CloudWatch (customer-tag-named alarm dimensions), CodeBuild (PLAINTEXT
env vars; name and type only), Cognito (identity-pool developer provider names
and group descriptions), ECS, Lambda, Security Hub (action target
descriptions), Organizations (account email/name), or IAM Identity Center
(`ssoadmin` principal display names).

Key service-specific IAM exclusions (enforced by SDK adapter reflection tests
and scanner struct-shape tests):

- **IAM Identity Center (`ssoadmin`)**: No inline policy bodies
  (`GetInlinePolicyForPermissionSet`), permissions boundary bodies
  (`GetPermissionsBoundaryForPermissionSet`), customer-managed policy bodies,
  application access-scope attributes (`GetApplicationAccessScope`,
  `ListApplicationAccessScopes`), or mutation APIs (`Create*`/`Update*`/
  `Delete*`/`Put*`/`Attach*`/`Detach*`/`ProvisionPermissionSet`).
- **Security Hub**: Only aggregate finding counts grouped by severity,
  standard, control, compliance status, and workflow status. No finding bodies,
  resource details, remediation text, notes, insight filters, or mutation APIs
  (`BatchUpdateFindings`, `BatchImportFindings`, `Enable*`/`Disable*`,
  `Create*`/`Update*`/`Delete*` insights/action targets).
- **Organizations**: Requires management-account or delegated-administrator
  credentials with `allowed_regions=["us-east-1"]`; non-org credentials emit
  bounded `organizations_org_access_skipped` warning/status/metric evidence.
- **WAFv2**: Persists counts, managed rule set references, and reference ARNs
  only — never IP set addresses, regex pattern bodies, rule `Statement` bodies,
  or mutation APIs. WAF Classic (v1) is excluded by construction.
- **Network Firewall**: Calls `DescribeRuleGroupMetadata` only — never
  `DescribeRuleGroup` (Suricata/stateless rule bodies), certificate bodies, TLS
  scope rule bodies, full policy rule bodies, or mutation APIs.
- **Inspector v2**: Needs only `inspector2:BatchGetAccountStatus`,
  `inspector2:ListFindingAggregations`, `inspector2:ListCoverage`, and
  `inspector2:ListFindings`. Emits bounded `cloud_security_finding` summaries
  (CVE ID, package, installed/fixed versions, remediation, EPSS score, affected
  resources; treat as exploitation-surface data) and per-resource posture rows.
  Never reads or grants `GetFilter`, `GetFindings`, `BatchGetFindingDetails`,
  `BatchGetCodeSnippet`, `GetSbomExport`, `GetCisScanReport`,
  `GetCisScanResultDetails`, finding descriptions, file paths, CIS scan
  results, or mutation APIs.
- **OpenSearch**: Control-plane reads only (`ListDomainNames`,
  `DescribeDomains`, `DescribePackages`, `ListDomainsForPackage`, `ListTags`,
  `ListCollections`, `BatchGetCollection`, `ListSecurityConfigs`,
  `ListVpcEndpoints`, `BatchGetVpcEndpoint`). Never constructs the domain HTTP
  endpoint (`_search`, `_index`, `_bulk`, etc.), never calls `GetIndex` or
  mutation APIs, and never persists master passwords, endpoint maps, access
  policy bodies (only referenced IAM role ARNs), package bodies, or saved
  objects. Requires no redaction key.

## Status And Failure Boundary

Start with collector status before changing scanner logic:

- `status` says whether the AWS read succeeded; `commit_status` says whether
  the fenced fact transaction reached Postgres. (`status=succeeded` with
  `commit_status=failed` means fix fact persistence before debugging reducers.)
- `api_call_count`, `throttle_count`, `budget_exhausted`, and
  `credential_failed` identify pressure, budget, and credential failures.
- `failure_class=permission_denied` or `unsupported_permission` means AWS
  returned a deterministic Smithy access-denied or unsupported-operation
  response for that `(account_id, region, service_kind)` scope. Treat it as
  missing evidence until IAM or service support changes, not as a reason to
  raise collector concurrency.
- `organizations_org_access_skipped` warnings identify Organizations claims
  without management-account or delegated-administrator access.
- Resource, relationship, and tag-observation counts show emitted fact volume.

### Transient Loader Failures And Carry-Forward

One claim commits one generation for every service it read. When a service's
loader is `throttled` or hits a `network_timeout`, the satellite emits a
`loader_failed` `aws_warning` and no facts for that service. The extension host
then carries that service's rows (including relationships) from the previous
pending or active generation into the new one for the warning's region and
`aws-global`, so the reducer does not retract them. When the warning stamps
`attributes.claim_regions` equal to `[warning.region]` (a single-region
sole-loader claim), the host carries every predecessor row of that service
regardless of payload `region` — including cross-region Security Hub findings
and Trusted Advisor checks/resources — recording `"sole_loader": true` on the
marker and `sole_loader=true` on the slice log. The generation payload records
carried slices under `aws_carry_forward`, and
`eshu_dp_aws_carry_forward_slices_total` counts outcomes. `access_denied`,
`permission_denied`, `not_found`, and `loader_error` are definitive answers,
not transient failures, and still retract.

Claim budget exhaustion is carried too: the satellite emits a `loader_failed`
warning with class `network_timeout` and `error_code` `ClaimBudgetExhausted`
(`recordBudgetExhausted` in `internal/live/collect_retry.go`), which the host
carries based on class.

Carry is bounded by `ESHU_AWS_CARRY_FORWARD_MAX_AGE` (default `72h`, valid
range `1h` to `720h`; out-of-range values fail worker startup; cannot be
disabled). A slice expires when host clock minus the oldest `observed_at`
among its carryable rows (excluding Inspector2 posture rows, each aged by its
own `observed_at`) exceeds the bound; carried rows keep their original
`observed_at`. An expired slice carries nothing and retracts through
supersession while keeping its `aws_warning`; the next failed claim reports
`no_source_rows`.

Alert on:

- any increase of `eshu_dp_aws_carry_forward_slices_total{outcome="expired"}`
  (inspect `aws carry-forward slice decided` logs for `service`, `region`,
  `error_class`, `error_code`, `carried_age_seconds` or `age_unknown=true`,
  `max_age_seconds`, and `expired_fact_count`).
- `eshu_dp_aws_carry_forward_age_seconds{outcome="carried"}` exceeding two scan
  intervals.

**Known limits and gaps:**

- **Successor guard on expired slices**: If expired slices held over half of
  the prior generation's collector rows, the successor guard refuses the new
  generation (`destructive_successor_refused`). Raising
  `ESHU_AWS_CARRY_FORWARD_MAX_AGE` helps only up to `720h`; past that, the
  scope stays wedged until the failed service answers.
- **Trusted Advisor**: Carries across all regions (including `null` region) on
  single-region sole-loader claims. On multi-region claims (or without
  `claim_regions`), Trusted Advisor rows are not carried: the finding reducer
  keeps prior checks on a transient warning alone, and the successor guard
  adjusts totals under `rule="non_carried_loader_failure"`.
- **SSM host inventory**: Never carried by design. On transient failure, the
  graph keeps each host's committed inventory (`unknown`, then `stale` past its
  age bound), carry-forward reports `no_source_rows`, and active-generation
  reads (such as SBOM host attachment) see no host rows. To avoid rejecting
  other services' fresh rows on SSM-heavy scopes, the successor guard accounts
  for transient whole-service `loader_failed` warnings
  (`attributes.effect=loader-failed`, `throttled` or `network_timeout`) from
  non-carried services (`ssm_host_inventory` per failed region, `trustedadvisor`
  account-wide on non-sole-loader claims) when the successor emits no own rows
  for that slice, re-running the half-prior ratio check on surviving
  non-warning rows against the adjusted prior
  (`rule="non_carried_loader_failure"` on
  `eshu_dp_ingestion_successor_guard_decisions_total`). Non-transient failures,
  warning-only successors, silent losses in non-throttled regions, and expired
  carried services still fail the guard.
- **Cross-region Security Hub findings**: Carried across all regions on
  single-region sole-loader claims; on multi-region claims, findings whose
  payload `region` differs from `warning.region` retract until the next
  successful read.

### Cut Inspector2 Posture Reads

When the satellite stops an Inspector2 vulnerability posture read early (claim
deadline, record budget, or error), it emits the rows read so far marked
`truncated` plus a `loader_failed` `aws_warning` for `inspector2` with
`attributes.effect=posture-truncated`. Regardless of `error_class`, the host
carries unread posture rows from the prior generation:

- Freshly emitted resources take the new row; carried rows keep their original
  `observed_at` and prune individually past `ESHU_AWS_CARRY_FORWARD_MAX_AGE`.
- When at least one row carries, `aws_carry_forward` records `effect`
  `posture-truncated`. Finding retraction is unchanged.
- On `eshu_dp_aws_carry_forward_slices_total`, a cut counts as `expired` only
  when zero rows carried and at least one expired; partly expired cuts count as
  `carried` (logging `expired_fact_count`); cuts with nothing to carry count as
  `no_source_rows` (distinguished by `reemitted_fact_count`).

## Telemetry

Dashboard starting points:

- runtime health: `eshu_runtime_health_state{service_name="collector-aws-cloud"}`
- account concurrency: `eshu_dp_aws_claim_concurrency`
- scanner latency: `eshu_dp_aws_scan_duration_seconds`
- API pressure: `eshu_dp_aws_api_calls_total`, `eshu_dp_aws_throttle_total`,
  `eshu_dp_aws_assumerole_failed_total`
- pagination: `eshu_dp_aws_pagination_checkpoint_events_total`
- org credential boundary: `eshu_dp_aws_org_access_skipped_total`
- emitted facts: `eshu_dp_aws_resources_emitted_total`,
  `eshu_dp_aws_relationships_emitted_total`,
  `eshu_dp_aws_tag_observations_emitted_total`

Metric labels may include account and region. They must not include ARNs, tags,
digests, policy JSON, secret names, parameter names, queue names, object keys,
or raw AWS error payloads.

## Related Docs

- [AWS Collector Scanner Coverage](collector-aws-cloud-scanners.md)
- [Collector Runtime Services](../deployment/service-runtimes.md#collector-control-plane-and-satellite-matrix)
- [Collector Environment](../reference/environment-variables.md#subsystem-contracts)
- [Helm Collector And Webhook Values](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-collector-and-webhook-values.md)
- [Collector And Reducer Readiness](../reference/collector-reducer-readiness.md)
