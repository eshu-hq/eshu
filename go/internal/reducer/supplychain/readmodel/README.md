# internal/reducer/supplychain/readmodel

Reducer-side projector for the supply-chain current-state read models
(#12257). It turns one scope generation's facts into rows for:

- `sbom_components_current`
- `security_scanning_alerts_current`
- `cicd_runs_current`
- `cicd_deployments_current`

The tables, locking, fencing, and prune rules belong to the store in
`internal/storage/postgres/supply/readmodel`. This package decodes facts,
builds typed rows, and makes one batched write per call.

## Where It Runs

A `Projector` has no domain of its own. `go/cmd/reducer` builds one with
`newSupplyChainReadModelProjector` and passes it to `reducer.DefaultHandlers`
as `SupplyChainReadModelProjector`. The default domain catalog then sets an
optional hook on three existing handlers, and only when the projector is
non-nil:

| Handler | Hook field | Method | When |
| --- | --- | --- | --- |
| `sbomattest` attachment | `ComponentProjector` | `ProjectSBOMComponents` | After the attachment write, with the attached documents' subject digest, repositories, and workloads. |
| `securityalert` reconciliation | `ScanningAlertProjector` | `ProjectScanningAlerts` | Before evaluation, on an unpartitioned intent or partition 0, from its own kind load. |
| `cicdrun` correlation | `ReadModelProjector` | `ProjectCICD` | After the correlation write, with the generation's own facts and, for a run-less delta, the rebuilt run snapshot. |

A projection error fails the intent. The handler records the projector's
quarantined facts once, deduplicated with its own list.

## Exported Surface

- `Projector`, `NewProjector`, `Writer` — the projector and the store
  interface it writes through.
- `ProjectSBOMComponents` / `SBOMRequest` / `DocumentContext` /
  `SBOMFactKinds`.
- `ProjectScanningAlerts` / `ScanningAlertsRequest` /
  `ScanningAlertFactKinds` / `PurgeRetiredScopeScanningAlerts` /
  `RetiredScopePurgeRequest` / `RetiredScopePurgeResult`. `ScanningAlertsRequest.ResolveRepository` is a
  `graphmodel.RepositoryResolver`; the handler passes the same resolver it
  builds for the alert graph, so this package never imports the handler.
- `ProjectCICD` / `CICDRequest` / `CICDFactKinds`.
- `Result` — store counts, `Built`, `Quarantined`, and `Repositories`
  (`RepositoryResolutionCounts`, scanning alerts only).

## Rules

- Only facts of the request's own scope and generation are projected.
  Tombstones become deletions.
- Every fact is decoded through a `schemadecode` seam. A malformed fact, a
  blank identity, or an unparseable timestamp is quarantined as
  input_invalid; the rest of the batch still projects.
- An SBOM document is listed for prune only when it was decoded in this
  generation and none of its components were quarantined. A tombstoned
  `sbom.document` is listed the same way with no live components, so the
  store prunes every component of the retracted document its fence
  outranks. Duplicate document facts keep the highest fence. A quarantined
  component with no readable `document_id` blocks every prune in the call.
- Scanning alert rows carry metadata only. The Secret Scanning contract is
  closed: a payload with an undeclared key, such as a raw secret, fails
  decode and is quarantined, so it never reaches a row.
- Scanning alert rows are keyed by the canonical `repository:r_<hex>` id the
  read-model queries and scoped repository grants filter on (#12784). With
  a resolver, a resolved alert or tombstone takes the canonical id, keeps
  the raw provider id on `provider_repository_id` (filled from the raw
  `repository_id` when the fact carries none), and passes the raw id as
  `SupersededRepositoryID` so the store deletes the row stored under it. An
  unresolved or ambiguous repository keeps its raw id and is counted, never
  dropped or quarantined. Without a resolver, rows keep the decoded id.
- A CI run's environment is the lexically first environment observation for
  its (provider, run, attempt). A blank attempt reads as `"1"`.
- A run-less delta generation that observes environments carries a
  `CICDRequest.PatchSnapshot`. `ProjectCICD` then reads environments from the
  snapshot and re-projects its retained runs under each run fact's own
  fence, so an environment-only delta updates `cicd_runs_current.environment`.
  A deployment-only delta re-projects no run.
- A call with no rows, deletions, or coverage verdicts makes no store call
  (generations carrying neither scanning alerts nor explicit
  `security_alert.scanning_coverage` facts fail closed without synthesizing a
  complete verdict). A scanning-alert call carrying explicit
  `security_alert.scanning_coverage` verdicts still writes even with zero
  alerts, allowing literal zero-alert and mixed empty-surface generations to
  persist coverage and sweep superseded rows when proven complete (#13065).
  An SBOM call that lists a fully replaced document still writes, so the
  store can prune it.
- Scanning alert projections fold each decoded alert's typed `collection_*`
  coverage stamp (`factschema/v0.1.0-rc.28`, `collector/v0.2.0-rc.5`) and any
  non-tombstoned explicit `security_alert.scanning_coverage` verdict
  (`factschema/v0.1.0-rc.29`, #13065) into one verdict per `(alert_kind,
  provider)`. Any incomplete alert or explicit verdict, truncation, or
  incomplete reason yields `incomplete`; when alerts are present, complete
  requires an explicit `complete` stamp on every alert (unstamped-only groups
  with no explicit verdict stay unstamped, while unstamped alerts mixed with
  complete stamps or explicit coverage fail closed with
  `unstamped_alerts_present`); when zero alerts are present, an explicit
  `complete` `scanning_coverage` verdict proves `complete`; tombstoned
  `scanning_coverage` facts are ignored for completeness; and every verdict
  carries the call's quarantine count. `ScanningAlertsRequest.WholeGeneration`
  (the security-alert handler's generation-wide load, once per generation) is
  what lets a proven-complete verdict sweep superseded store rows; a
  single-partition call persists its verdict but never sweeps. Secret
  scanning alerts and `scanning_coverage` remain closed-world: undeclared
  keys quarantine at decode and block sweeping.

## Telemetry

Each call emits `eshu_dp_supply_chain_read_model_rows_total{table,outcome}`
with outcomes `projected`, `stale_skipped`, `deleted`, `pruned`,
`quarantined`, and `superseded`, and logs
`supply chain read model projection completed` with `scope_id`,
`generation_id`, `read_model`, the counts, `superseded`,
`fence_rejection_reason`, and `duration_seconds`. `fence_rejection_reason`
is `superseded_generation` (another generation was active; INFO),
`stale_fence` (stored rows outranked some rows under the generation-aware
fence, #12769; WARN), or `none` (INFO). The caller's active span gets
`supply_chain.stale_skipped` and `supply_chain.fence_rejection_reason`.

A scanning alert call run with a resolver also logs `repositories_resolved`,
`repositories_unresolved`, and `repositories_ambiguous` (distinct repository
identities by outcome) and sets `supply_chain.repositories_resolved`,
`supply_chain.repositories_unresolved`, `supply_chain.repositories_ambiguous`,
and `supply_chain.pruned` on the span. `pruned_count` and the `pruned` row
outcome count superseded alias rows the store deleted. The log is WARN when
either unresolved or ambiguous count is non-zero: those alerts stay under the
raw provider id, which canonical repository filters do not match. A sweep
additionally logs `scanning alert coverage sweep applied` with `swept_count`
and `legacy_retained_count` (never-canonicalized rows the sweep kept).
`PurgeRetiredScopeScanningAlerts` (#9071) logs `retired scope scanning alerts
purged` (or `retired scope scanning alerts skipped` when superseded by a newer
non-retirement generation) with `scope_id`, `generation_id`, `deleted_alerts`,
`deleted_coverage`, `superseded`, and `duration_seconds`.

## Verification

```bash
go -C go test -race -count=1 ./internal/reducer/supplychain/readmodel \
  ./internal/reducer/sbomattest ./internal/reducer/securityalert \
  ./internal/reducer/cicdrun
```
