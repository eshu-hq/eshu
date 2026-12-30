# githost

## Purpose

`go/internal/collector/githost` implements the pure-Go core-host side of Eshu's
Git repository collector. It is wired into `cmd/collector-git`,
`cmd/ingester`, `cmd/bootstrap-index`, and `cmd/eshu` (via
`internal/cli/localsupervisor`) so all 12 Eshu core binaries compile with
`CGO_ENABLED=0` and zero parser/tree-sitter/CGO dependencies.

All parsing, SCIP indexing, content-store redaction, and Git fact generation
run out-of-process inside `eshu-collector-git-satellite`, invoked over
`collector-sdk/v1alpha4` NDJSON streaming via
`go/internal/collector/gitsatellite`.

## Responsibilities

- **Configuration & env contracts**: `LoadRepoSyncConfig`,
  `NormalizeFilesystemConfigForBootstrap`, `LoadDiscoveryOptionsFromEnv`,
  `LoadSnapshotSCIPConfig`, `LoadGoTypesEnabledFromEnv`, `LoadEmitDataflowGate`,
  `LoadWebhookTriggerHandoffConfig`.
- **Repository discovery & selection**: `DiscoverFilesystemRepositoryIDs`
  (delegates to `internal/collector/discovery/repo`),
  `NativeRepositorySelector` (GitHub App/PAT org listing, GitLab group listing,
  explicit rules, filesystem sync via `githost/fscopy`, sharding, pinned refs,
  basename collision reporting, `repomembership.Observer`).
- **Webhook handoff & priority**: `WebhookTriggerRepositorySelector`,
  `PriorityRepositorySelector`, sweep-yield probe, selection backpressure
  (`WireSelectionBackpressure`).
- **Incremental delta & pre-parse skip**: `DeltaBaselineResolver`, optional
  `DeltaChainDepthResolver` (`maxDeltaChainDepth = 32`,
  `delta_chain_depth_exceeded` cap), incremental `activeCommit..newRef` delta
  resolution under the metadata-only `fullCommit..newRef` 50% cumulative growth
  valve (`delta_exceeds_base_half`), per-repo `internal/collector/discovery/manifest` +
  `githost/fscopy` incremental filesystem deltas with `OnCommitted` manifest
  persistence, `DeltaIncremental` + `ReposDir` forwarding to the satellite,
  reconcile rotation, reindex watermarks (`WebhookTriggerRepositorySelector`
  leaves `Interval: 0` to defer scheduled 24h/`graph_dirty` reconciles to
  `NativeRepositorySelector` while honoring explicit fleet and per-repository
  reindex watermarks), and host-side `githost/preparse` skip/reproject
  execution.
- **Git lock recovery**: Stale `.lock` files aged past 5 minutes are removed
  with a `WARN` `"git stale lock removed"` log and retried across fetch,
  checkout, symbolic-ref, and worktree operations. Standard checkouts enforce
  strict containment inside `.git/`; linked worktrees enforce dual containment
  inside the per-worktree `gitdir` (`index.lock`, `HEAD.lock`, `shallow.lock`,
  etc.) and the validated secondary `commondir` resolved relative to `gitdir`
  per `gitrepository-layout(5)` strictly for allowlisted shared locks
  (`packed-refs.lock`, `config.lock`, `shallow.lock`, and `refs/**/*.lock`),
  rejecting sibling `worktrees/**`, `modules/**`, `logs/**`, `objects/**`,
  arbitrary top-level locks, and main-checkout per-worktree locks. Symlinked `.git`/`commondir`
  pointer files, symlinked directories or lock files, and escaping paths fail
  closed. Killed fetch attempts sweep newly created `.lock` files across the
  validated root(s) before retrying while preserving older locks. Both paths
  require the single-writer-per-checkout invariant (no concurrent live `git`
  writer on the same checkout or shared `commondir`).
- **Streaming orchestration**: `GitSource` runs largest-first two-lane worker
  scheduling (`SnapshotWorkers`, `LargeRepoThreshold`,
  `LargeRepoMaxConcurrent`, `StreamBuffer`) using `len(repo.FileTargets)`
  without full-repo `countRepositoryFiles` directory walks on delta
  repositories, lazily verifies satellite readiness once per source
  (`VerifyReadiness`, zero satellite spawns on idle polls), and streams each
  repository through `gitsatellite.Client.StreamRepository` with fail-closed
  `ErrMissingDeltaIncremental` verification on incremental deltas.

## Telemetry

Preserves every existing Prometheus metric, OTel span, env var, and structured
log field unchanged: `collector.stream`, `scope.assign`,
`fact.emit`, `eshu_dp_collector_observe_duration_seconds`,
`eshu_dp_scope_assign_duration_seconds`, `eshu_dp_repo_snapshot_duration_seconds`,
`eshu_dp_repos_snapshotted_total`, `eshu_dp_fact_emit_duration_seconds`,
`eshu_dp_facts_emitted_total`, `eshu_dp_large_repo_classifications_total`,
`eshu_dp_large_repo_semaphore_wait_seconds`, all git sync/reconcile/delta
metrics, and adds the structured `WARN` `"git stale lock removed"` log
(`lock_path`, `lock_age_seconds`, and repository context).

## Verification

```bash
cd go && CGO_ENABLED=0 go test -count=1 ./internal/collector/githost/...
cd go && go test -race -count=1 ./internal/collector/githost/...
```
