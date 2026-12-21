# Security projector intents

## Purpose

This package recognizes security-alert and AWS security-group facts and builds
the reducer intents that reconcile alerts and materialize security-group nodes
and reachability edges.

## Ownership boundary

The package owns only trigger selection and reducer-intent values. The root
`internal/projector` package validates scope-generation boundaries, constructs
and owns the immutable fact lookup, assembles families, sorts the final intents,
and owns projection lifecycle, queue writes, retries, and telemetry. Reducer
handlers own payload validation, graph materialization, readiness publication,
and relationship endpoint resolution.

## Exported surface

- `BuildSecurityAlertReconciliationReducerIntent` recognizes provider-alert and
  package-registry-package facts and emits one scope-keyed intent.
- `BuildSecurityAlertReconciliationReducerIntents` partitions large
  multi-repository org-wide alert generations deterministically by sorted
  `repository_id` into bounded `:part:` intents (`SecurityAlertReconciliationMaxAlertsPerPartition`
  alerts / `SecurityAlertReconciliationMaxRepositoriesPerPartition` repositories
  per partition, hashed `EntityKey` with no raw repository names), keeps the
  single unpartitioned intent for single-repo, small multi-repo, and
  package-registry scopes (#12475), and emits a single unpartitioned intent
  carrying `scope_retirement: true` (`FactID == ""`) for an empty
  `security_alert` generation whose `FreshnessHint` is
  `shard.RetirementFreshnessHint` (#9071).
- `BuildCloudSecurityFindingMaterializationReducerIntent` schedules normalized
  `cloud_security_finding`, `cloud_resource_vulnerability_posture`,
  `cloud_trusted_advisor_check`, `cloud_trusted_advisor_resource`, and
  security-finding control-plane (`aws_securityhub_hub`, `aws_inspector2_account`,
  `aws_guardduty_detector`, `aws_trusted_advisor_account`,
  `aws_organizations_account`) materialization. A live `aws_warning` that decodes
  and names guardduty, securityhub, inspector2, or trustedadvisor
  (`inspector` counts as inspector2 and `trusted_advisor` counts as
  trustedadvisor, per `internal/security/finding.WarningCoverageService`)
  also triggers it, so a denied, skipped, or expired service retracts its
  stale findings (or, for trustedadvisor, its stale checks). A transient
  trustedadvisor warning (`throttled` or `network_timeout`, per
  `IsTransientTrustedAdvisorErrorClass`) is the exception: it covers
  nothing in the reducer, so it triggers no pass. On a scope dedicated to
  one service (`DedicatedServiceSlice`) only that service's warning
  triggers (`WarningCoversSlice`), because that pass retracts the service
  whenever it runs. Any other slice label, such as `core`, marks a
  multi-service shard, which takes every covered service's warning like an
  unsliced scope. A warning for another account never triggers
  (`WarningAccountMatches`). An Inspector2 warning with effect
  `posture-truncated` (eshu-hq/eshu#12540) triggers the pass too, so the pass
  replaces the posture set; the reducer counts it for no finding service, so
  the rest of the generation decides finding retraction. The same effect on
  another service's warning is an ordinary loader failure of that service. A
  live, decodable `aws_service_attempt` with `outcome == "succeeded"` for the
  scope's account naming a finding service (`guardduty`, `securityhub`, or
  `inspector2`, per `FindingAttemptCoverageService`) covered by the scope's
  slice (`WarningCoversSlice`) also triggers it (eshu-hq/eshu#12522) so clean
  zero-finding, zero-detector generations retract stale findings; `failed`,
  `degraded`, non-finding (`ec2`, `s3`, `trustedadvisor`), slice-mismatched,
  foreign-account, tombstoned, and undecodable attempts never trigger.
- `BuildSecurityGroupEndpointMaterializationReducerIntent` schedules CIDR and
  prefix-list endpoint nodes.
- `BuildSecurityGroupRuleMaterializationReducerIntent` schedules security-group
  rule nodes.
- `BuildSecurityGroupReachabilityMaterializationReducerIntent` schedules
  reachability edges.

See `doc.go` for the caller contract shared by all four builders.

## Dependencies

Builders depend on `internal/projector/intent.FactLookup`; this package must not
import the root projector package. The three security-group builders use the
same `aws_resource_materialization:<scope>` acceptance-unit key so endpoint,
rule, and security-group-node readiness can gate edge projection together.

## Telemetry

This package emits no signal directly. Root intent enqueue remains covered by `eshu_dp_reducer_intents_enqueued_total`; reducer handlers retain execution, retry, dead-letter, readiness, and graph-write telemetry.

## Gotchas / invariants

- Alert reconciliation accepts exactly provider-alert, provider code and
  secret scanning alert (#12257), and package-registry package kinds, while
  security-group builders accept exactly AWS security-group-rule facts.
  Scanning alert kinds never enter repository partition buckets; partition 0
  carries them.
- The earliest accepted fact in original generation order anchors `FactID`;
  duplicates do not create duplicate family intents. On partitioned org-wide
  alert generations, each partition anchors on its own earliest alert fact and
  partition 0 owns any malformed alert missing `repository_id` via
  `include_unscoped_alerts=true` so quarantine runs exactly once.
- A nonblank source-ref system wins; collector kind is the trimmed fallback.
- Empty generations and generations without the accepted kind emit no intent,
  except empty `security_alert` retirement generations carrying
  `shard.RetirementFreshnessHint`, which emit one unpartitioned
  `scope_retirement: true` intent (`FactID == ""`) to drive the fenced scanning
  readmodel purge (#9071).
- Root rejects stale or cross-scope facts before calling these builders.
- Matching fact kinds intentionally trigger even when payloads are malformed;
  reducer handlers retain validation, retry, and dead-letter ownership. The
  exceptions are `aws_warning` and `aws_service_attempt`, which trigger only
  when they decode and match the scope's account and slice.
- Root owns dispatcher order and deterministic final sorting. Reducer queue and
  graph-write contracts continue to own idempotency and retry behavior.

## Verification

Run the package contract tests, root ordered fan-out parity and probe-count
tests, the full projector package tree, package-doc and path mirrors, dirgate
and telemetry coverage checks, and the six-run same-shape benchmark.

## Related docs

- [Projector architecture](../README.md)
- [Intent contract](../intent/README.md)
- [Cypher performance](../../../../docs/public/reference/cypher-performance.md)
