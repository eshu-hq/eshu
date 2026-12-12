# AWS freshness scheduler planner

## Purpose

`freshness` turns a batch of claimed AWS freshness triggers into one
workflow run and one claimable work item per unique
`(account_id, region, service_kind)` target, without contacting AWS or
resolving credentials.

## Ownership boundary

This package owns `PlanRequest`, the AWS collector instance's `target_scopes`
parsing and normalization, the target authorization decision, trigger
coalescing, and deterministic workflow-row construction. The parent
coordinator retains the `AWSFreshnessPlanner` interface
(`service_aws_freshness.go`), the trigger claim/lease/reap loop, scheduling
order, the plan-key clock, durable open-target admission, retries, and
telemetry. Methods on `coordinator.Service` remain in the parent package.

`service_aws_freshness.go` keeps the `AWSFreshnessPlanner` interface and names
`freshness.PlanRequest` in its method signature; `WorkPlanner`
satisfies it structurally, with no explicit declaration and no import of the
parent package.

## Exported surface

- `PlanRequest` carries the collector instance, the claimed trigger batch, the
  observation time, and the plan key.
- `WorkPlanner` implements the parent's `AWSFreshnessPlanner` interface via
  `PlanAWSFreshnessWork`.
- `TargetScope` is one normalized `target_scopes[]` entry: the authorized
  account, regions, and service kinds.
- `ParseTargetScopes` decodes and normalizes the whole `target_scopes` array
  from an AWS collector instance configuration document.
- `TargetAuthorized` reports whether a freshness target falls inside at least
  one normalized scope.
- `ComponentTargetScope`, `ParseComponentTargetScopes`,
  `MatchComponentTarget`, and `ErrInvalidComponentTargetScopes` (#12470) parse
  and match the `target_scopes` block of a `collector-aws-cloud` component
  activation for the root's component route (`../../../service_aws_freshness_component.go`).
  The parse is strict on shape (a non-empty list of objects with a 12 digit
  `account_id` string and non-empty `allowed_regions` and `allowed_services`
  string lists, no blank or `*` entries) and lenient on names: values are
  trimmed and lowercased like the component's own parser, and an unknown
  service such as `trustedadvisor` is kept so it never matches but does not
  make the activation unroutable. Other keys (`assume_role`, per-service
  settings) are ignored. `MatchComponentTarget` accepts an `aws-global`
  trigger region without an `allowed_regions` entry and returns the narrowest
  matching entry's `allowed_services` count, the root's first tie-break.
- `CheckServiceSlice` and `ServiceSliceError` (#12543) reject a host scope
  slice that `secfinding.DedicatedServiceSlice` dedicates to one service while
  any `target_scopes` entry allows another. Root's `Config.Validate` runs it,
  so the coordinator fails startup. On a dedicated slice, a block the parser
  rejects, or no block, also fails, wrapping
  `ErrInvalidComponentTargetScopes`: the services cannot be verified. A
  multi-service slice is not checked.

The component parse, match, and slice-check names are exported for the same reason `gcp` exports
`EnabledScopes` and `ValidateClaimSchedulerConfiguration`: root code needs the
child's configuration parsing and must not reach into private types. See
`doc.go` for the godoc contract.

## Why the shared parsing is exported rather than copied

Two root files depend on this parsing for reasons of their own:

- `service_aws_freshness.go` calls `ParseTargetScopes` and `TargetAuthorized`
  in `findAWSFreshnessInstance` to route a claimed trigger to the collector
  instance allowed to collect it.
- `scheduled/planner.go` — a different, extracted family — calls
  `ParseTargetScopes` and plans from `[]TargetScope`.

`oci/registry` (#6491) keeps its own copy of the five-line pure `firstNonBlank`
helper rather than exporting it, and that remains right for a helper of that
size. This block is not that: it is roughly eighty lines of configuration
decoding plus the authorization predicate, and root's routing filter and the
planner's rejection are two halves of one decision. Two copies that drift
would silently disagree about which AWS targets a collector instance may
collect. So this follows the `gcp` precedent instead — one definition,
exported — and keeps `firstNonBlank`-style duplication for genuinely tiny pure
helpers.

`scheduled`'s own exported `ScanEnabled` still decodes the
configuration document itself, because it reads the sibling
`scheduled_scan_enabled` flag with different blank-input and validation
semantics. Its inline struct keeps the `target_scopes` field so a
type-malformed `target_scopes` array fails there exactly as it did before this
move.

## Dependencies

`internal/security/finding` supplies `DedicatedServiceSlice`, the slice rule
the finding reducer reads. `internal/coordinator/aws/freshness` supplies `StoredTrigger`, `Target`,
the freshness/scope/acceptance identities, and `SupportsServiceKind`, which
rejects a configured `service_kind` outside the host-owned schedulable
vocabulary (pinned to the scanner registry). `contract` validates plan keys.
`facts`, `scope`, and `workflow` provide stable identities and durable row
contracts. This package does not import its parent and performs no I/O.

## Telemetry

None. Planning inherits the parent reconcile metrics, the AWS freshness
handoff counters, and workflow/claim status.

## Gotchas / invariants

- Run IDs are `aws:<instance_id>:webhook:<plan_key>`. Work-item and generation
  IDs are a function of instance, plan key, and the target's `scope_id`;
  `GenerationID` and `SourceRunID` are deliberately equal. `FairnessKey` is
  `aws:<instance_id>:<account_id>` — per account, not per target, so one
  account cannot starve another.
- Targets are coalesced by `FreshnessKey()` and emitted sorted by that key, so
  two triggers on the same tuple produce one work item and the plan is
  deterministic.
- One unauthorized target fails the whole plan; it is not silently dropped.
  Root filters first in `findAWSFreshnessInstance`, so an unauthorized target
  reaching the planner means the two sides disagreed — keep them on the one
  shared `TargetAuthorized`.
- `allowed_regions` and `allowed_services` reject empty and `*` wildcard
  entries, and every `service_kind` must satisfy
  `awsfreshness.SupportsServiceKind` against the static host vocabulary
  (pinned to the scanner registry by
  `TestSupportedServiceKindsMatchScannerRegistry`). No bindings import is
  needed; the empty-registry failure mode no longer exists.
- Requested-scope metadata carries only `collector_instance_id` and, per
  target, `account_id`, `region`, `service_kind`, and `scope_id` — never
  credentials or the raw configuration.
- The `scheduled_scan_enabled` flag lives in the same configuration document
  but belongs to the scheduled AWS family at root; this package does not read
  it.

## Related docs

- `go/internal/coordinator/README.md`
- `docs/public/reference/source-layout.md`
