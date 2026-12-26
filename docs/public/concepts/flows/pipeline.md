<!-- docs-catalog
title: Pipeline and Correlations Flow
description: Maps Eshu's projector flow, every reducer waiting line, cross-source correlation triggers, and the supply-chain impact path.
type: concept
audience: practitioner, operator, contributor
entrypoint: false
landing: false
-->

# Pipeline and Correlations Flow

This companion to the [Eshu Flow Atlas](index.md) maps the write-side pipeline
from committed facts through source-local projection, reducer queues,
cross-source correlations, and supply-chain impact evaluation.

## Projector

The projector turns one scope's committed facts into source-local graph nodes,
publishes phase checkpoints other stages wait on, and enqueues reducer work.

```mermaid
flowchart TB
  Q["Projector queue\npoll 1s, backoff to 5s"] --> Claim["Claim\n1-minute lease + heartbeat"]
  Claim --> Gates["Pre-write gates\ndelta fence, source pacing,\nlarge-repo semaphore"]
  Gates --> Load["Load facts\ndelta over union base"]
  Load --> Marker["Write marker\nretry marker deferrals"]
  Marker --> Build["Build projection\nvalidate, intents per fact"]
  Build --> Canon["Canonical graph write\nnodes via EdgeWriter"]
  Canon --> Phase["Publish phases\ncanonical_nodes_committed"]
  Phase --> Content["Content-store write\nfiles, entities, refs"]
  Content --> Enq["Enqueue reducer intents\nON CONFLICT DO NOTHING"]
  Enq --> Ack["Ack when scope free\nsucceeded"]
  Phase -->|publish fails + repair wired| Repair["Repair queue\nre-gate row"]
```

- **Walk**: Workers poll (1s, backing off to 5s), claim a 1-minute lease with
  heartbeat, pass pre-write gates (delta fence, source pacing, large-generation
  semaphore), load delta facts over the union base, write a restartable marker,
  validate schemas and build one reducer intent per fact, write canonical nodes
  via `EdgeWriter`, publish `canonical_nodes_committed` phase checkpoints
  (required before ack; failures route to repair), write Postgres content rows
  (fingerprint change enqueues drift), enqueue reducer intents
  (`ON CONFLICT DO NOTHING`), and ack only when the scope is free. Superseded,
  claim-lost, and shutdown-cancelled items take terminal non-failure paths.
- **Where it waits**: Projector queue leases, source-pace release,
  large-generation semaphore, union-base readiness, write-marker deferral
  retries, phase publication/repair, and the downstream reducer queue.
- **Proof signals**: Logs (`starting projector`,
  `projector work stage completed`, `build_projection`/`canonical_write`/
  `intent_enqueue` counts, `projection succeeded`,
  `projector delta refused before projection`); metrics for claim, fact-load,
  build, canonical writes, intents enqueued, ack deferrals, and completions.
  Code: `go/internal/projector/` (`service.go`, `runtime/projection.go`,
  `runtime/stages.go`, `runtime/phase.go`). Knobs: `ESHU_PROJECTOR_WORKERS`,
  `LargeGenThreshold`, `LargeGenMaxConcurrent`, `ESHU_CANONICAL_WRITE_TIMEOUT`.

## Reducer queues

Every waiting line in the reducer path lives here (for the drain-loop chart,
see `go/internal/reducer/queue-and-runners.md`).

```mermaid
flowchart TB
  Proj["Projector enqueues\npending, no lease"] --> Adm{"Admission gate\ndepth < high-water mark?"}
  Adm -->|no: 5m wait, retry| Proj
  Adm -->|yes| RQ["Reducer queue\nfact_work_items"]
  RQ --> Claim["Claim\nSKIP LOCKED + recheck:\nreadiness, generation fence,\nconflict domain, visibility"]
  Claim --> Lease["Lease triple\nowner + expiry + attempt\nheartbeat renews"]
  Lease --> Exec["Execute handler"]
  Exec --> Ack["Ack variants\nper-domain completion events"]
  Ack --> XScope["Cross-scope completion\ncross_scope_completion_events"]
  XScope --> RQ
  Exec --> SPI["Shared projection\nshared_projection_intents"]
  Exec --> WinQ["Winners dirty queue\ndirty_staging -> dirty_log"]
  Exec --> AssetQ["Asset dirty triggers\nsupply_chain_impact_asset_dirty_triggers\nSKIP LOCKED + lease + version CAS"]
  AssetQ -->|"ReopenHolderDetailed"| RQ
  Exec --> Retry{"Retryable\n+ budget left?"}
  Retry -->|yes| Wait["Waiting set-aside (reducer_waiting_items)\nor timer backoff (retrying)"]
  Wait --> RQ
  Retry -->|no| DL["Dead letter\ntriage metadata"]
  Sweep["Generation sweep\nold rows to superseded"]
  Reopen["Maintenance reopen\none transaction + breaker"]
  Reopen -->|reopen| RQ
  Reopen -->|park| Stay["Stay succeeded\nnext pass re-lists"]
  WC["Control-plane queue\nworkflow_work_items\nseparate table + lifecycle"]
```

### Main reducer queue (`fact_work_items`)

- **States**: `pending`, `retrying`, `claimed`, `running` do work; `succeeded`,
  `dead_letter`, and `superseded` (never replays) are terminal.
- **Claim & lease**: `FOR UPDATE SKIP LOCKED` claims recheck domain readiness,
  read-only generation fence, conflict-domain uniqueness (partial unique
  index), dual-clock visibility, and fairness rank. Leases carry
  `(owner, expiry, attempt)`; heartbeats renew only on exact match; a lost
  lease before start re-queues quietly rather than dead-lettering.
- **Retries & dead letters**: Explicitly retryable errors and transient
  Postgres SQLSTATEs (statement/lock timeout, deadlock, serialization failure,
  shutdown, connection exception, too many connections) retry up to 3 attempts
  with exponential backoff capped at 1h; explicit non-retryable errors win;
  readiness waits do not spend budget. Dead letters record triage cause.
- **Requeue labels**: Every return to an outstanding reducer row stamps
  `last_requeue_reason` from a closed vocabulary (`retry`, `readiness wait`,
  `waiting wake`, `maintenance reopen`, `producer activation`,
  `completion wake`, `cross-scope replay`, `holder fanout`, `retouch`,
  `admin replay/reopen`, `recovery re-drive`), measured by
  `eshu_dp_reducer_requeue_total`. Projector rows keep this column `NULL`.
- **Ack variants**: Generic ack fences the lease; identity/CI acks emit
  completion events; workload acks re-trigger catalog rows; batch acks collapse
  duplicates.

### Other waiting lines and stuck-queue triage

- **Waiting set-aside (`reducer_waiting_items`)**: Parked rows waiting on
  activation, phase commit, producer finish, or watermark (10m backstop, 5m
  audit).
- **Control-plane queue (`workflow_work_items`)**: Separate fair-claim table
  with fencing tokens for scanner/collector workflow claims.
- **Cross-scope completion (`cross_scope_completion_events`)**: Producer-ACK
  events coalesced into consumer reopens or `cross_scope_replay_required`
  flags.
- **Shared projection (`shared_projection_intents` + `shared_projection_partition_leases`)**:
  Partitioned edge writes gated on `graph_projection_phase_state` (for example
  `workload_materialization` gating `handles_route` and `runs_in`).
- **Winners dirty queue (`supply_chain_impact_winners_dirty_staging` → `dirty_log`)**:
  Keyed invalidations drained by the single-leased winners maintainer to
  advance `supply_chain_impact_winners_materialization.materialized_at`.
- **Asset dirty triggers (`supply_chain_impact_asset_dirty_triggers`)**:
  Coalesced per-asset wakes (`dirty_version`, `claim_owner`, `claim_until`)
  drained via `SKIP LOCKED` across `supply_chain_impact`, `winners`, and
  `maintenance` lanes, handing active scopes to `fact_work_items` via
  `ReopenHolderDetailed`, guarding `manifest_dependency`-only markers, clearing
  triggers via lease-and-version CAS
  (`WHERE asset_scope_id = $1 AND dirty_version = $2 AND claim_owner = $3`),
  and backing off transient errors with `claim_until`.
- **Admission backpressure gate (`ESHU_REDUCER_ADMISSION_HIGH_WATER_MARK`,
  default `10000`)**: Defers projector enqueues up to
  `ESHU_REDUCER_ADMISSION_MAX_WAIT` (`5m`) before retryable failure.
- **Maintenance reopen**: Backfills evidence and reopens unlocked rows in one
  transaction under a memo gate and half-pool wave cap (on pools >= 20).
  Unreached partitions write to `deferred_maintenance_reopen_owed` and replay
  oldest-first on later passes, bypassing the memo gate. Both whole and
  targeted passes (`targeted/write.go`) call `RecordReopenOwedBeforeFanIn`
  before memos commit so mid-pass crashes recover cleanly (`eshu-bootstrap-index`
  is the sole exception because it runs a full-corpus reopen directly).
- **Triage**: Rising `pending` with flat `succeeded` → drain bottleneck;
  retrying surge → inspect triage metadata; cadence waves + breaker logs or
  rising `eshu_dp_maintenance_reopen_owed_oldest_age_seconds` → collapsed
  upstream signal (fix upstream, do not add workers). Code:
  `go/internal/storage/postgres/reducer_queue*.go`,
  `go/internal/reducer/service*.go`.

## Cross-source correlations

Collectors write single-scope snapshots; correlations join across scopes into
the graph, Postgres read tables, or derived facts read by downstream groups.

```mermaid
flowchart LR
  subgraph C["Collectors"]
    SRC["Code, packages, registries"]
    INFRA["Cloud, IaC, K8s, CI/CD"]
    OPS["Advisories, alerts, incidents, docs"]
  end
  FACTS[("Facts in Postgres\none snapshot per scope")]
  subgraph R["Correlation groups"]
    RC["Code"]
    RS["Supply chain"]
    RL["Cloud and state"]
    RR["Runtime and delivery"]
  end
  OUT["Graph, read tables,\nAPI and MCP answers"]

  SRC --> FACTS
  INFRA --> FACTS
  OPS --> FACTS
  FACTS --> RC & RS & RL & RR
  RR -. "workload & platform rows" .-> RS
  RL -. "cloud resources" .-> RC
  RR -. "workloads" .-> RC
  RC & RS & RL & RR --> OUT
```

Dotted arrows mark derived-output dependencies. A correlation starts or
re-opens via eight mechanisms:

| Mechanism | How it works | Typical consumers |
| --- | --- | --- |
| New own-scope snapshot | Normal projector enqueue on new generation commit. | Every correlation |
| Completion announcement | Producer finishes and re-opens active consumers (or flags in-flight replay). | Supply-chain impact (image identity, CI/CD), value-flow refresh |
| Keyed producer finish | Re-opens only runs matching the same repository key. | Service catalog, deployable unit, workload materialization |
| Producer-activation settle | Active generation re-opens runs sharing image keys or cloud ARNs. | Image identity, K8s materialization, AWS drift |
| Maintenance re-open | Post-ingest pass checks six cross-scope correlations on fingerprint change. | Deployable unit, workload, service catalog, K8s, image identity, AWS drift |
| Holder fan-out | A finding change re-opens scopes holding a copy of the finding. | Supply-chain impact |
| Parked wait | Waits on a named upstream dependency and wakes when it finishes. | Supply-chain impact, security alerts, advisory groups |
| Timed sweep | Periodic scheduled pass independent of source events. | Config-state drift (5m), search index |

To diagnose stale correlations, confirm snapshot commit via
`/api/v0/index-status` and `/admin/status`, check queue state above, and
consult [Troubleshooting](../../operate/troubleshooting.md) or
`docs/internal/correlation-atlas/README.md`.

## Supply-chain impact

This is the deepest reducer path: vulnerability and SBOM evidence becomes
per-scope findings, winners, advisory groups, and holder/asset re-evaluations.

```mermaid
flowchart TB
  Intent["Reducer intent claimed\nsupply_chain_impact handler"] --> Gates["Pre-load gates\nmanifest marker, SBOM wait,\nproducer floor"]
  Gates --> Load["Evidence load\nown scope, repo, manifest,\nSSM host cross-scope, reachability"]
  Load -.->|"ListSSMHostFactEnvelopes"| AWS["AWS SSM host\nplatform + app rows"]
  Load --> Scope["Scoped recompute\nfast path or full fallback"]
  Scope --> Build["Build + suppress\nfindings, one suppression index"]
  Build --> Tx["Write transaction\nlock, diff, fence, upsert supports"]
  Tx --> Guard["Write-on-change guard\ndigest + evidence-set check"]
  Guard -->|"upsert / retract"| Dirty["Winners dirty queue\ndirty_staging -> dirty_log"]
  Dirty --> Win["Winners maintainer\ncanonical_winners + watermark"]
  Guard --> Adv["Advisory-group projection"]
  Win -->|"30m post-claim stale bound"| Adv
  Adv -->|"watermark behind"| Wait["reducer_waiting_items"]
  Guard --> Fan["Holder fan-out\nReopenHolderDetailed"]
  Fan --> RQ["Same reducer queue"]
  Guard -->|"coalesced asset trigger"| AssetQ["Asset dirty triggers\nSKIP LOCKED + version CAS"]
  Intent -.->|"Catalog/asset index path (default-on)"| CatIdx["vuln_catalog_* / asset_*_keys\n+ winners cve_owner_idx"]
  CatIdx -.->|"set-based invalidation"| AssetQ
  AssetQ -->|"ReopenHolderDetailed"| RQ
```

- **Walk**: Claim intent → pre-load gates (bounded SBOM/manifest waits and
  image-identity/CI producer floor) → load own-scope, repo, manifest,
  cross-scope SSM host rows, OS advisories, reachability, and alerts →
  stamped fast-path recompute (or full fallback) → build `host_sbom`/
  `host_inventory`/package findings and apply suppressions → upsert into
  supports table under conflict-domain lock (write-on-change guard skips
  no-op replays) → keyed winners reconciliation (alongside online
  `known_exploited` fill `startKnownExploitedFillIfEnabled`) → enqueue
  advisory-group projections → fan out holder reopens and coalesce per-asset
  dirty triggers.
- **Catalog & asset key indexes (default-on)**: Controlled by default-true
  flags (`ESHU_SUPPLY_CHAIN_IMPACT_ASSET_INDEX_BACKFILL_ENABLED`,
  `ESHU_SUPPLY_CHAIN_IMPACT_ASSET_OWNED_EVALUATION_ENABLED`,
  `ESHU_SUPPLY_CHAIN_IMPACT_VULN_INTEL_CUTOVER_ENABLED`), a resumable
  WAL-paced backfill runs `supply_chain_impact_owner_scope_fill_v2` for
  non-derived `image:`, `scanner-worker:`, `scanner_worker:`,
  `sbom_attestation:`, and `sbom-attestation:` scopes (excluding
  `image://derived/`), builds `vuln_catalog_package_index`,
  `vuln_catalog_cpe_index`, `asset_dependency_keys`, and `asset_cpe_keys`, and
  drains `asset_owned_eval_v1` triggers. Once converged (fail-closed via
  `supply_chain_impact_catalog_asset_index_not_ready`), `vuln-intel://` passes
  sync catalog indexes and run set-based invalidation into
  `supply_chain_impact_asset_dirty_triggers` instead of global fan-out.
- **Amplification guards & proof**: Scoped re-derivation, holder prefilter,
  identity gates, in-flight narrowing, write-on-change guard, and keyed winners
  ticks cap fan-out; monitor statement durations, supports/rekey/fan-out
  counters, and retractions. Code: `go/internal/reducer/supplychain/core/`,
  `go/internal/storage/postgres/supply_chain_impact_*.go`.

Related: [Eshu Flow Atlas](index.md),
[Freshness and Convergence](../../operate/freshness-convergence.md).
