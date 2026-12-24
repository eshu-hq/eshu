# Collector Status

## Purpose

`internal/status/collector` owns the collector-fleet family of the status
report: claim backpressure, fact evidence, generation dead letters, the
readiness catalog, promotion proofs, the unified runtime-status view, and
vulnerability-intelligence source checkpoints. It exists so the root
`internal/status` package (which aggregates every family into `RawSnapshot`
and `Report`) has one place that owns "is this collector working, and why
not."

## Ownership boundary

This package owns collector-fleet evidence and its derived readiness
verdicts. It does not own coordinator registration data beyond
`InstanceSummary` (the rest of `CoordinatorSnapshot` stays in root, since it
aggregates counts across every collector), AWS scan-row shape (owned by
`cloud`, imported here), or Terraform-state, semantic-extraction, queue, or
generation evidence (each owns its own leaf).

The root aggregates every family leaf into `RawSnapshot` and `Report`, so the
root imports the leaves. That makes the dependency direction one-way: leaves
and root may import `collector`; `collector` may import neither the root nor
a sibling leaf, with one declared exception — `collector` imports `cloud` to
fold `cloud.AWSScanStatus` rows into `RuntimeStatus`, because AWS cloud-scan
evidence is one of the inputs the unified runtime view merges alongside
coordinator registration, vulnerability-source evidence, and fact evidence.

## Exported surface

- `BackpressureSnapshot` — bounded claim pressure for one collector
  family/instance/source-system tuple
- `FactEvidence`, `EvidenceSourceCleanScan` — persisted source, reducer, and
  clean-scan fact evidence for one collector runtime, without source payload
  identifiers. Zero-fact `clean_scan` rows with non-zero timestamps represent
  active, non-stream-dropped zero-fact generations and transition health from
  `registered` to `observed` with a distinct blocker
  (`"clean scan completed with zero facts"`) rather than
  `"no fact evidence observed yet"`, without creating phantom unregistered rows
  when multiple coordinator instances exist (#12477)
- `GenerationDeadLetterSnapshot` — collector generation commit failures
  quarantined before normal queue rows existed
- `CatalogEntry`, `DefaultCatalog`, `KnownKinds` — the readiness catalog:
  every known collector family, in `scope.AllCollectorKinds` order
- `RuntimeStatus`, `RuntimeStatuses` — the unified operator view of one
  collector runtime identity, merged from coordinator registration, AWS
  scans, vulnerability sources, and fact evidence
- `PromotionProof`, `PromotionProofs`, `PromotionOptions`, `RetiredInstance`,
  `FamilyProof`, `RollupFamilyProofs` — the deterministic per-family/instance
  promotion verdict (implemented, partial, failed, stale, gated, disabled,
  permission_hidden, unsupported), family rollup, non-blocking retired disabled
  sibling metadata (#12218), AWS warning rollups (`DeniedServices`,
  `SkippedServices`, `WarningCount`, `WarningsTruncated`, raising health to
  `partial` instead of `observed`), and blockers
- `TerminalFailure` (with the operator acknowledgement flag, #8830),
  `AcknowledgedFailure` (the distinct sub-record an acknowledged failure leaves
  on `RuntimeStatus` and `PromotionProof`), `BoundedFailureClassForKind`,
  `BoundedFailureClassForInstance`, `BoundedFailureClasses`,
  `FailureClassesForKind`, `ExtensionDefinedFailureToken`,
  `BoundedFailureOperation` — the
  newest unresolved terminal work-item failure per instance and the
  per-kind allowlist that bounds its class (the common classes, the extension
  host classes every kind admits, each first-party kind's own, and one token
  for extension-defined classes on kinds that are not first-party or
  on an extension-hosted instance, `InstanceSummary.ExtensionHosted`, #8951) and
  operation tokens; `RuntimeStatus` and
  `PromotionProof` carry the result as `LastFailure*` fields (#8803)
- `VulnerabilitySourceState` — one durable vulnerability-intelligence source
  checkpoint. Its runtime health follows the terminal status, except that a
  succeeded row with `FreshnessState` `stale` reads `stale`, not `observed`
  (#9477). Health ranks `degraded` > `stale` > `partial` > `observed`, matching
  the promotion severity order, and stale health maps to promotion `stale`.
- `InstanceSummary` — the operator-visible shape of one configured collector
  instance (used by root's `CoordinatorSnapshot`)

See `doc.go` for the full godoc contract.

## Dependencies

- `internal/status/shared` — `NamedCount`, JSON scalar helpers, duration
  clamping
- `internal/status/cloud` — `AWSScanStatus`, folded into `RuntimeStatus`
  (the one declared leaf-to-leaf exception)
- `internal/scope` — `scope.CollectorKind`, `scope.AllCollectorKinds` for
  the readiness catalog

## Telemetry

None. This package performs no I/O; it derives readiness and runtime-status
views from data the root's status reader already gathered.

## Gotchas / invariants

- `RuntimeStatuses`, `PromotionProofs`, and the catalog's
  `PresentCatalog` helper take the collector-native `Evidence` value
  (coordinator instances, AWS scans, vulnerability sources, and collector
  fact evidence) instead of the root `Report` type, because this package
  cannot import root `Report`. Callers project with
  `report.CollectorEvidence()` and call
  `collector.RuntimeStatuses(report.CollectorEvidence())` and
  `collector.PromotionProofs(report.CollectorEvidence(), opts)` directly;
  the transitional `status/compat_collector.go` forwarders are deleted.
- Nearly every render/clone/JSON-projection function in this family
  (`renderCollectorBackpressureLines`, `renderCollectorRuntimeStatusLines`,
  `renderCollectorPromotionProofLines`, `renderVulnerabilitySourceLines`,
  `renderCollectorGenerationDeadLetterLine`, `cloneCollectorBackpressure`,
  `cloneVulnerabilitySourceStates`, `cloneCollectorGenerationDeadLetterSnapshot`,
  `collectorBackpressureJSONRows`, `collectorRuntimeStatusesJSON`,
  `collectorPromotionProofsJSON`, `vulnerabilitySourcesJSON`) is called
  directly from root `status.go`/`json.go`/`coordinator.go` today and is
  currently unexported. All of it must become exported on the move so the
  root can call it as `collector.RenderBackpressureLines`, etc.
- `vulnerabilitySourcesJSON` (moving here from `json_cloud.go`) returns
  `[]vulnerabilitySourceJSON`, but that struct type is defined in root
  `json.go`, not in `json_cloud.go`. It is not in this leaf's stated file
  list. The wire type must move here too (as `VulnerabilitySourceJSON`) or
  the function cannot compile in this package — confirm this before treating
  the move as complete.
- `CoordinatorSnapshot` and `CoordinatorRecentFailures` (the rest of
  `coordinator.go`) stay in root; only `InstanceSummary` moves here. Root's
  remaining `coordinator.go` will reference `collector.InstanceSummary` and
  `collector.BackpressureSnapshot` (via `CoordinatorSnapshot`'s
  `CollectorBackpressure` field) and must call the exported
  `collector.RenderBackpressureLines` from `renderCoordinatorLines`.
- `DefaultCatalog` synthesizes a display name and marks `ClaimDriven: true`
  for any `scope.AllCollectorKinds` entry with no declared metadata, so a new
  collector kind always gets a readiness lane instead of being silently
  hidden.
- `PromotionProofs` evaluates per-instance promotion state in fixed precedence —
  disabled, then failed, then gated, then stale, then implemented/partial — so
  the most actionable blocker is always first. At the family level, active
  (non-disabled) instances are authoritative for `PromotionProofs` and
  `RollupFamilyProofs`: `PromotionDisabled` is reported only when zero enabled
  instances exist for the family, and retired disabled sibling instances are
  surfaced separately as non-blocking historical metadata in
  `RetiredDisabledInstances` (#12218).
- `BackpressureSnapshot`, `GenerationDeadLetterSnapshot`, and the age fields
  on `RuntimeStatus`-adjacent rows are clamped through
  `shared.NonNegativeDuration`; a negative age from a status-read clock skew
  must never render.
- The `*JSON` projections are the operator-facing wire contract (status HTTP
  surfaces and MCP status tools) and are locked by byte-for-byte goldens in
  `internal/status/testdata/`; a failure there is a real API break to
  justify.

Registered collector rows keep their coordinator-registration detail when
ordinary source evidence raises health to `observed`. The unregistered detail
appears only without a matching registration; a specific failure detail still
replaces the registration detail when it explains degraded health. This changes
operator status text, with no new metric, span, or log field.

## Related docs

- `docs/internal/naming.md` — the nesting rules this leaf was created under
- Issue #6775 — the `internal/status` nest that introduced this package

## SDK alias ownership

Symbols in this package alias `github.com/eshu-hq/eshu-sdk/runtimecontract/status/collector` for core callers
(eshu-sdk#143 AC3); behavior is owned by the SDK package with zero
behavior change.
