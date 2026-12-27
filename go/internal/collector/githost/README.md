# githost

## Purpose

`go/internal/collector/githost` implements the pure-Go core-host side of Eshu's
Git repository collector (Arbiter Fork 3). It is wired into `cmd/collector-git`,
`cmd/ingester`, and `cmd/bootstrap-index` so all 12 Eshu core binaries compile
with `CGO_ENABLED=0` and zero parser/tree-sitter/CGO dependencies.

All parsing, SCIP indexing, content-store redaction, and Git fact generation
run out-of-process inside `eshu-collector-git-satellite`, invoked over
`collector-sdk/v1alpha4` NDJSON streaming via
`go/internal/collector/gitsatellite`.

## Responsibilities

- **Configuration & env contracts**: `LoadRepoSyncConfig`,
  `NormalizeFilesystemConfigForBootstrap`, `LoadDiscoveryOptionsFromEnv`,
  `LoadSnapshotSCIPConfig`, `LoadEmitDataflowGate`,
  `LoadWebhookTriggerHandoffConfig`.
- **Repository discovery & selection**: `DiscoverFilesystemRepositoryIDs`
  (delegates to `internal/fsrepodiscovery`),
  `NativeRepositorySelector` (GitHub App/PAT org listing, GitLab group listing,
  explicit rules, filesystem sync via `githost/fscopy`, sharding, pinned refs,
  basename collision reporting, `repomembership.Observer`).
- **Webhook handoff & priority**: `WebhookTriggerRepositorySelector`,
  `PriorityRepositorySelector`, sweep-yield probe, selection backpressure
  (`WireSelectionBackpressure`).
- **Incremental delta & pre-parse skip**: `DeltaBaselineResolver`, optional
  `DeltaChainDepthResolver` (32-hop `delta_chain_depth_exceeded` cap),
  incremental `activeCommit..newRef` delta resolution under the 50% cumulative
  growth valve (`delta_exceeds_base_half`), per-repo `internal/fsmanifest` +
  `githost/fscopy` incremental filesystem deltas with `OnCommitted` manifest
  persistence, `DeltaIncremental` + `ReposDir` forwarding to the satellite,
  reconcile rotation, reindex watermarks (webhook selector defers scheduled
  24h/`graph_dirty` reconciles to `NativeRepositorySelector` while honoring
  explicit reindex watermarks), and host-side `githost/preparse`
  skip/reproject execution.
- **Streaming orchestration**: `GitSource` runs largest-first two-lane worker
  scheduling (`SnapshotWorkers`, `LargeRepoThreshold`,
  `LargeRepoMaxConcurrent`, `StreamBuffer`) using `len(repo.FileTargets)`
  without full-repo directory walks on delta repositories, verifies satellite
  readiness lazily once per source (`VerifyReadiness`), and streams each
  repository through `gitsatellite.Client.StreamRepository`.

## Telemetry

Preserves every existing Prometheus metric, OTel span, env var, and structured
log field unchanged (Arbiter Fork 3.8): `collector.stream`, `scope.assign`,
`fact.emit`, `eshu_dp_collector_observe_duration_seconds`,
`eshu_dp_scope_assign_duration_seconds`, `eshu_dp_repo_snapshot_duration_seconds`,
`eshu_dp_repos_snapshotted_total`, `eshu_dp_fact_emit_duration_seconds`,
`eshu_dp_facts_emitted_total`, `eshu_dp_large_repo_classifications_total`,
`eshu_dp_large_repo_semaphore_wait_seconds`, and all git sync/reconcile/delta
metrics.

## Verification

```bash
cd go && CGO_ENABLED=0 go test -race -count=1 ./internal/collector/githost/...
```
