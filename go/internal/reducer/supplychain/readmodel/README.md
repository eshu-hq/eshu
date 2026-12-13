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
  `ScanningAlertFactKinds`.
- `ProjectCICD` / `CICDRequest` / `CICDFactKinds`.
- `Result` — store counts, `Built`, and `Quarantined`.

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
- A CI run's environment is the lexically first environment observation for
  its (provider, run, attempt). A blank attempt reads as `"1"`.
- A run-less delta generation that observes environments carries a
  `CICDRequest.PatchSnapshot`. `ProjectCICD` then reads environments from the
  snapshot and re-projects its retained runs under each run fact's own
  fence, so an environment-only delta updates `cicd_runs_current.environment`.
  A deployment-only delta re-projects no run.
- A call with no rows or deletions makes no store call. An SBOM call that
  lists a fully replaced document still writes, so the store can prune it.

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

## Verification

```bash
go -C go test -race -count=1 ./internal/reducer/supplychain/readmodel \
  ./internal/reducer/sbomattest ./internal/reducer/securityalert \
  ./internal/reducer/cicdrun
```
