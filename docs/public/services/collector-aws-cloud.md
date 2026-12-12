# AWS Cloud Collector

Use this page to understand the AWS collector's runtime boundary and operator
path. Credentials, IAM, and redaction live in
[AWS Collector Security And Config](collector-aws-cloud-security.md). Scanner
coverage lives in [AWS Collector Scanner Coverage](collector-aws-cloud-scanners.md).

AWS cloud collection runs from its extracted satellite
(`eshu-hq/eshu-collector-aws-cloud`): a claim-driven worker for AWS control-plane metadata.
It claims coordinator-created `(account_id, region, service_kind)` work, checks
the selected collector instance, obtains claim-scoped credentials, runs one
metadata-only scanner, records scanner status, and commits reported facts
through the ingestion boundary.

It does not schedule AWS work, mutate AWS resources, write graph truth, or
infer service ownership.

| Runtime | Value |
| --- | --- |
| Binary | `/usr/local/bin/collector` in the satellite image (`ghcr.io/eshu-hq/eshu-collector-aws-cloud`) |
| Kubernetes shape | component-extension activation (seeded); legacy optional `Deployment` chart template kept |
| Command package | `eshu-hq/eshu-collector-aws-cloud` (extracted; in-tree `go/cmd/collector-aws-cloud/` removed) |
| Runtime package | `go/internal/collector/awscloud/awsruntime/` (core-owned kernel) |
| Scanner bindings aggregator | `go/internal/collector/awscloud/awsruntime/bindings/` |
| Service package root | `go/internal/collector/awscloud/service/` |
| Per-service binding | `go/internal/collector/awscloud/service/<svc>/runtimebind/` |

## Operator Path

1. Run the workflow coordinator in active claim mode.
2. Configure one enabled `aws` collector instance with `claims_enabled=true`.
3. Use exact target scopes: 12-digit account, concrete regions, concrete
   service kinds, per-account concurrency, and one credential mode.
4. Provide the satellite redaction key through the activation config when any
   target scope enables Batch, CloudWatch, Cognito, ECS, Lambda, Security Hub,
   or Organizations. Batch needs it because job-definition container
   environment values can carry secrets and are redacted before persistence.
   CloudWatch needs it because alarm metric dimension values can be
   customer-tag-named and are redacted before persistence; Cognito needs it
   for identity-pool developer provider names and group descriptions.
5. Check `/healthz`, `/readyz`, `/metrics`, and `/admin/status?format=json`.
6. Confirm scanner status and commit status before debugging reducer or query
   results.

## Runtime Flow

```text
ESHU_COLLECTOR_INSTANCES_JSON
  -> select aws instance
  -> claim workflow item
  -> parse account/region/service target
  -> authorize target scope
  -> acquire credentials
  -> run scanner
  -> commit reported source facts
  -> write scanner and commit status
  -> heartbeat/release claim
```

Facts are reported evidence. Reducer domains decide whether AWS observations
become drift, ownership, deployment, or graph truth.

## Status And Failure Boundary

Start with collector status before changing scanner logic:

- `status` says whether the AWS read succeeded.
- `commit_status` says whether the fenced fact transaction reached Postgres.
- `api_call_count`, `throttle_count`, `budget_exhausted`, and
  `credential_failed` identify pressure, budget, and credential failures.
- `failure_class=permission_denied` or `unsupported_permission` means AWS
  returned a deterministic Smithy access-denied or unsupported-operation
  response for that `(account_id, region, service_kind)` scope. Treat it as
  missing evidence until IAM or service support changes, not as a reason to
  raise collector concurrency.
- `organizations_org_access_skipped` warnings identify Organizations claims
  where the assumed role or workload identity was not usable from the
  management account or a delegated administrator.
- Resource, relationship, and tag-observation counts show emitted fact volume.

`status=succeeded` with `commit_status=failed` means AWS collection worked and
fact persistence failed. Fix that before debugging downstream reducers.

Do not broaden IAM or raise concurrency first. Prove whether the blocker is
credentials, AWS throttling, pagination, fact commit, or downstream reducer
work.

### Transient loader failures

One claim commits one generation for every service it read. When a service's
loader is `throttled` or hits a `network_timeout`, the satellite emits a
`loader_failed` `aws_warning` and no facts for that service. The extension
host then carries that service's rows, relationships included, from the
previous pending or active generation into the new one, for the warning's
region and `aws-global`, so the reducer does not retract them. When the
warning stamps `attributes.claim_regions` equal to `[warning.region]` (a
single-region sole-loader claim, `#12482`), the host proves that failing
loader was the sole loader for that service in the claim and carries every
predecessor row of that service regardless of payload `region` — including
cross-region Security Hub findings and Trusted Advisor checks/resources
(recording `"sole_loader": true` on the marker and `sole_loader=true` on the
slice log). The generation payload records each carried slice under `aws_carry_forward`, and
`eshu_dp_aws_carry_forward_slices_total` counts the outcome.
`access_denied`, `permission_denied`, `not_found`, and `loader_error` are
answers, not transient failures, and still retract.

Budget exhaustion is carried too. The `eshu-collector-aws-cloud` satellite
reports a service the claim budget skipped as a `loader_failed` warning with
class `network_timeout` and `error_code` `ClaimBudgetExhausted`
(`recordBudgetExhausted` in its `internal/live/collect_retry.go`, pinned there
by `TestCollectReportBudgetExhaustionReturnsPartialResult`). The host carries
it like a throttled one because of the class; the carry never looks at the
error code. If the satellite changes that class, the slice retracts instead.

Carry is bounded by age. A slice expires when the host clock minus the oldest
`observed_at` among its carryable rows, Inspector2 vulnerability posture rows
aside, is more than `ESHU_AWS_CARRY_FORWARD_MAX_AGE`; exactly the bound still
carries. An expired slice carries nothing, posture rows included. In a slice
that does carry, and in a cut read, each posture row is also aged by its own
`observed_at`, so a row an earlier cut carried does not expire a service that
fails later. The default is `72h`, the valid range is `1h` to `720h`, and
a value outside it fails startup of the AWS component-extension worker with an
error naming the variable. There is no value that turns the bound off. Carried
rows keep their original `observed_at`, so a service that stays down is bounded
by its last successful read, not by its latest claim.

An expired slice carries nothing. Its rows retract through the normal
supersession path, the same as `access_denied`; its `aws_warning` stays, the
claim commits, and no marker is written for it. The next failed claim finds
no rows for the service and reports `no_source_rows`. A later successful read
restores the service.

Alert on:

- any increase of `eshu_dp_aws_carry_forward_slices_total{outcome="expired"}`:
  a service lost facts because it kept failing, or its posture read kept being
  cut, past the bound. The
  `aws carry-forward slice decided` log line names the service, region,
  `error_class`, `error_code`, `carried_age_seconds`, `max_age_seconds`, and
  `expired_fact_count`. When the oldest row has no `observed_at`, the line
  carries `age_unknown=true` instead of `carried_age_seconds`.
- `eshu_dp_aws_carry_forward_age_seconds{outcome="carried"}` observations
  above two of your scan intervals: the service has failed more than one scan
  in a row and is on its way to expiry.

Known limit: expiry retracts rows through supersession, and the successor
guard refuses a generation that holds less than half of the previous
generation's collector rows. If expired slices held more than half of the
previous generation's rows, the guard refuses the new generation, the previous
one stays active, and nothing newer lands until the service answers or you
raise `ESHU_AWS_CARRY_FORWARD_MAX_AGE`. Raising the bound only helps while the
oldest carried row is at most 720h old, the largest value the variable
accepts. Past that, the AWS scope stays wedged until the failed service
answers: the extension-host path has no operator setting that attests the
deletion and bypasses the guard. The refusal shows up as a refused commit with
`destructive_successor_refused`.

Known gaps:

- Trusted Advisor rows carry only on single-region sole-loader claims
  (`attributes.claim_regions` equal to `[warning.region]`, `#12482`): the host
  carries `cloud_trusted_advisor_check` and `cloud_trusted_advisor_resource`
  rows across all regions (including `null` region) under
  `ESHU_AWS_CARRY_FORWARD_MAX_AGE`, and sole-loader Trusted Advisor warnings do
  not bypass the successor guard via the non-carried probe. On multi-region
  claims (or claims without a matching single-region `claim_regions`
  attribute), Trusted Advisor rows are not carried: the finding reducer keeps
  prior Trusted Advisor checks in place on a transient warning alone (`#12523`)
  and the successor guard accounts for prior Trusted Advisor rows under
  `rule="non_carried_loader_failure"` (see below) so a Trusted-Advisor-heavy
  scope still commits every other service's fresh rows.
- SSM host inventory rows are not carried, by design. When the
  `ssm_host_inventory` discovery call is throttled or times out, the graph
  keeps each host's committed inventory and the host reads as `unknown`
  (`stale` once the committed capture is past its age bound). The carry-forward
  log and `eshu_dp_aws_carry_forward_slices_total` report the slice as
  `no_source_rows`. Reads that use only the active generation's facts, such as
  SBOM host attachment and supply-chain host reads, see no host rows for that
  generation. On an SSM-heavy scope where host rows were more than half of the
  prior generation's collector rows (measured on an 8-SSM / 2-S3 = 10-row
  fixture, where the throttled generation emitted 3 rows: 1 `aws_warning` plus
  2 fresh S3 rows), the raw half-prior `collector_ratio` check did trip and
  refused the whole generation (`3 * 2 < 10`), discarding every other service's
  fresh rows (eshu-hq/eshu#12590). The successor guard now accounts for
  transient whole-service `loader_failed` warnings (`throttled` or
  `network_timeout`, `attributes.effect=loader-failed`) from non-carried AWS
  services (`ssm_host_inventory` scoped by failed region, and `trustedadvisor`
  account-wide on non-sole-loader claims) when the successor emits no own rows for that slice: it probes
  the prior generation for those rows and `aws_warning` rows and applies the
  half-prior ratio check to the surviving non-warning total against the
  remaining comparable prior total (`rule="non_carried_loader_failure"` on
  `eshu_dp_ingestion_successor_guard_decisions_total`). A generation without a
  qualifying transient `loader_failed` warning, with only a non-transient
  failure (`access_denied`, `permission_denied`, `not_found`, `loader_error`),
  or with a warning-only successor (zero surviving facts) is still refused on
  the same shrink. When the raw `collector_ratio` check would refuse, the guard
  re-runs it on the adjusted totals (excluding only failed non-carried slices
  from the prior and `aws_warning` rows on both sides) and still refuses if the
  surviving non-warning total is under half of the adjusted prior — so drops in
  surviving services, silent losses in non-throttled regions, and expired
  carried services remain subject to that check.
- Security Hub findings aggregated from other regions keep the region they
  came from. On single-region sole-loader claims (`attributes.claim_regions`
  equal to `[warning.region]`, `#12482`), a transient Security Hub failure
  carries every predecessor finding regardless of payload `region`. On
  multi-region claims (or claims without `claim_regions`), findings whose
  payload `region` differs from `warning.region` are still not carried because
  another region's loader may have answered for them, so those cross-region
  findings retract until the next successful read.

### Cut Inspector2 posture reads

An Inspector2 vulnerability posture row describes one resource: its scan status
and finding counts. The satellite can stop that read early, at the claim
deadline, at its record budget, or on an error. It then emits the rows it did
read, marked `truncated`, and a `loader_failed` `aws_warning` for `inspector2`
and the region with `attributes.effect` `posture-truncated`. The rest of the
service answered, so only the posture set is partial.

The extension host carries the previous generation's posture rows that this
claim did not emit, whatever the warning's `error_class`:

- A resource the claim emitted takes the fresh row.
- Each carried row has its own age bound, the same
  `ESHU_AWS_CARRY_FORWARD_MAX_AGE`. Rows older than the bound drop out and are
  pruned; the others still carry.
- A resource that left the account stays in the posture set until a complete
  read, or until its row passes the bound.
- A resource the read does not reach keeps its original `observed_at`. If every
  scan is cut before that resource, its row passes the bound and is pruned.
- When at least one row carried, the generation payload records the cut under
  `aws_carry_forward` with `effect` `posture-truncated`.
- The warning carries no finding evidence, so it changes no finding
  retraction.

A generation without the warning prunes as before. A cut counts as `expired` on
`eshu_dp_aws_carry_forward_slices_total` only when no row carried and at least
one passed the bound. A partly expired cut counts as `carried`, and its
`aws carry-forward slice decided` log line reports `expired_fact_count`. A cut
with nothing to carry, because the previous generation had no posture rows or
the claim emitted all of them again, counts as `no_source_rows`;
`reemitted_fact_count` tells the two apart.

## Telemetry

Dashboard starting points:

- runtime health: `eshu_runtime_health_state{service_name="collector-aws-cloud"}`
- account concurrency: `eshu_dp_aws_claim_concurrency`
- scanner latency: `eshu_dp_aws_scan_duration_seconds`
- API pressure: `eshu_dp_aws_api_calls_total`,
  `eshu_dp_aws_throttle_total`, `eshu_dp_aws_assumerole_failed_total`
- pagination: `eshu_dp_aws_pagination_checkpoint_events_total`
- org credential boundary: `eshu_dp_aws_org_access_skipped_total`
- emitted facts: `eshu_dp_aws_resources_emitted_total`,
  `eshu_dp_aws_relationships_emitted_total`,
  `eshu_dp_aws_tag_observations_emitted_total`

Metric labels may include account and region. They must not include ARNs, tags,
digests, policy JSON, secret names, parameter names, queue names, object keys,
or raw AWS error payloads.

Collector Deployment Evidence: No Helm values, ServiceMonitor templates, ports,
or runtime command shape changed. The IAM source-fact expansion runs inside the
existing `collector-aws-cloud` Deployment and uses the current metrics endpoint.

## Related Docs

- [AWS Collector Security And Config](collector-aws-cloud-security.md)
- [AWS Collector Scanner Coverage](collector-aws-cloud-scanners.md)
- [Collector Runtime Services](../deployment/service-runtimes-collectors.md)
- [Helm Collector And Webhook Values](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-collector-and-webhook-values.md)
- [Collector And Reducer Readiness](../reference/collector-reducer-readiness.md)
