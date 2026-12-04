# Coordinator scheduling substrate

## Purpose

`schedule` collects the scheduling primitives shared by the coordinator root
and its `vulnerability` and `registry/package` families: target-class ranking,
derived-target skip evidence and budget accounting, rotation buckets, offsets and plan
keys for paging a derived target set, read-limit widening, and small
string-set and dependency-version helpers.

## Ownership boundary

This package owns the primitives themselves. It does not own a scheduler: the
coordinator root, `vulnerability`, and `registry/package` each keep their own
planner and `Service` methods and call into `schedule` for target ranking,
plan-key rendering, and rotation math. `schedule` imports nothing from the
coordinator root, so the root and both families can depend on it without a
cycle.

## Exported surface

- Target-class constants (`TargetClassConfiguredDirect`,
  `TargetClassOwnedPackage`, `TargetClassInstalledOS`,
  `TargetClassSBOMComponent`, `TargetClassBroad`) and `TargetClassRank`.
- `TargetCreatedAt` for Postgres-precision-safe target ordinal spacing.
- `DefaultReconcileInterval`, planning-mode constants
  (`PlanningModeRotating`, `PlanningModeSinglePass`) and
  `NormalizePlanningMode`.
- `DerivationEcosystems`, `StringSet`, `StringSetContains`,
  `SortedStringSetValues`, `DerivationLimit`.
- `InstancePhaseOffset` for deterministic per-instance phase staggering inside
  `[0, interval)` quantized to `reconcileInterval` (#12028).
- `DerivedTargetRotationOffset`, `DerivedTargetRotationOffsetWithPhase`,
  `DerivedTargetRotationOffsetForMode`,
  `DerivedTargetRotationOffsetForModeWithPhase`,
  `DerivedTargetRotationBucket`, `DerivedTargetRotationBucketWithPhase`,
  `DerivedTargetRotationBucketForMode`,
  `DerivedTargetRotationBucketForModeWithPhase`,
  `DerivedTargetWindowStartUnix`, `DerivedTargetWindowStartUnixWithPhase`,
  `DerivedTargetSlotLimitForMode`, `DerivedTargetPlanKey`,
  `DerivedTargetPlanKeyWithPhase`, `DerivedTargetReadLimit`. The owned-package
  reader selects hash slot `bucket mod P` (#9422); the installed-advisory
  readers still page by `bucket * limit` until #9427.
- `ExactOwnedDependencyVersion`, `ExactOwnedDependencyVersionForEcosystem`,
  `NonVersionOwnedDependencyPrefix`, `FirstNonBlank`.
- `ScanIntervalConfigKey`, `ParseScanInterval` (one configuration document),
  and `ParseScanIntervalValue` (the JSON value under that key). The
  coordinator validates and plans with them; the status reader in
  `storage/postgres` sizes the collector terminal-failure window (#8803) from
  `configuration->'scan_interval'` through `ParseScanIntervalValue`, so both
  read one configured value with the same rules.
- `DerivedTargetSkipEvidence` and its skip-reason constants, plus
  `DerivedTargetSkipEvidenceByReason`,
  `DerivedTargetSkipEvidenceByReasonForClass`, `RecordDerivedTargetSkip`, and
  `DerivedTargetBudgetSkipEvidence`.

See `doc.go` for the godoc contract.

## Dependencies

- Standard library only (`crypto/sha256`, `encoding/json`, `fmt`, `math`,
  `sort`, `strconv`, `strings`, `time`) plus `golang.org/x/mod/semver` for
  owned-dependency version validation.

The package does not import the parent coordinator package or either family
package.

## Telemetry

None. This package computes values consumed by the callers' reconcile passes;
it emits no metrics, spans, or logs of its own. `OwnedTargetRotationFreshness`
(#9775) derives the owned-package rotation period (slot count times interval)
and compares it with the freshness bound; the coordinator publishes the result.

## Gotchas / invariants

- `TargetClassRank` ranks an unrecognized class last (4) so it can never
  preempt a known class.
- `DerivedTargetRotationBucket` truncates the observed time with the same
  basis the plan key uses, and `DerivedTargetRotationOffset` is that bucket
  times the limit; changing the truncation basis in one without the other lets
  a rotating instance page to new targets under a stale plan key. A clock
  before 1970 clamps to bucket 0 so the SQL `MOD` stays non-negative.
- `DerivedTargetSlotLimitForMode` returns 0 for `single_pass`, which the
  owned-package reader treats as one slot (the first page of the whole set).
- `OwnedTargetRotationFreshness` saturates the period at the largest
  `time.Duration` instead of wrapping, so a huge slot count still reports a
  breach. An unknown slot count (zero or less) is not a breach.
- `DerivedTargetPlanKey` returns a fixed `<prefix>-single-pass` key for
  single-pass mode and an interval-truncated timestamp key for rotating mode;
  callers must not mix the two modes for the same plan without also changing
  the key.
- `ExactOwnedDependencyVersion` rejects ranges, tags, and non-registry
  references (git/http/workspace/etc. prefixes) even when they parse as valid
  semver after a `v` prefix is added.
- `ExactOwnedDependencyVersionForEcosystem` is the rule the vulnerability
  planner applies. The owned-package resolver in `storage/postgres` calls it
  too, so a stored row the planner would never query is not reported as
  affected by a changed OSV name.
- `DerivedTargetReadLimit` widens by exactly one row
  (`budgetExhaustionLookahead`) so a caller can distinguish "exactly at
  budget" from "budget exhausted with more waiting"; it returns the raw limit
  unchanged when the limit is non-positive.

## Related docs

- `go/internal/coordinator/README.md`
- `go/internal/coordinator/vulnerability/intelligence_scheduler.go`
- `go/internal/coordinator/registry/package/scheduler.go`
- `docs/public/reference/source-layout.md`
