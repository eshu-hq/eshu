<!-- docs-catalog
title: Supply-Chain Impact Flow
description: The deepest reducer path, from vulnerability evidence to holder fan-out.
type: concept
audience: practitioner, operator, contributor
entrypoint: false
landing: false
-->

# Supply-Chain Impact Flow

This is the longest road in the reducer: vulnerability and SBOM evidence
becomes per-scope findings, findings become winners, and each change fans
out to every holder scope that depends on it. It crosses the reducer queue
three times.

```mermaid
flowchart TB
  Intent["Reducer intent claimed\nsupply_chain_impact handler"] --> Gates["Pre-load gates\nmanifest marker, SBOM wait,\nproducer floor"]
  Gates --> Load["Evidence load\nown scope, repo, manifest,\nstabilize, expand, SSM host\ncross-scope, reachability"]
  Load -.->|"ListSSMHostFactEnvelopes\nby instance"| AWS["AWS collector scope\nSSM host platform +\napplication rows"]
  Load --> Scope["Per-item scope recompute\nstamped fast path,\nfull fallback"]
  Scope --> Build["Build + suppress\nfindings, one suppression index"]
  Build --> Tx["Write transaction\nlock, diff, fence, upsert\nsupports-only copy"]
  Tx --> Guard["Write-on-change guard\ndigest + evidence-set check"]
  Guard -->|"fact_upsert / fact_retract"| Dirty["Winners dirty queue\ndirty_staging -> dirty_log"]
  Dirty --> Win["Winners maintainer\nkeyed tick -> canonical_winners\n+ materialized_at watermark"]
  Guard --> Adv["Advisory-group projection\nenqueued after commit"]
  Win -->|"must cover enqueue/reopen time\n(30m post-claim stale bound)"| Adv
  Adv -->|"watermark behind"| Wait["reducer_waiting_items\nnot_ready -> stale dead_letter"]
  Guard --> Fan["Holder fan-out reopen\nflag live items, enqueue missing,\nwildcard * above CVE cap"]
  Fan -->|"ReopenHolderDetailed\nresets attempt=0, class=NULL"| RQ["Same reducer queue\nconsumers re-run"]
  Guard -->|"coalesced asset trigger"| AssetQ["Asset dirty triggers\nsupply_chain_impact_asset_dirty_triggers\nSKIP LOCKED + claim_until + version CAS"]
  Intent -.->|"Stage 2B-1 cutover (default-on):\nvuln-intel:// skips finding writes\nand global FindHolderScopes"| CatIdx["Catalog & asset key indexes\nvuln_catalog_* / asset_*_keys\n+ winners cve_owner_idx"]
  CatIdx -.->|"set-based invalidation\n(fail-closed readiness gate)"| AssetQ
  AssetQ -->|"ReopenHolderDetailed\n(Stage 2A alongside FindHolderScopes;\nStage 2B-1 asset-owned eval)"| RQ
```

## Walk

1. **Claim.** The reducer claims a supply-chain-impact intent off the main
   queue.
2. **Pre-load gates.** Wait for the manifest marker and SBOM attachments
   (bounded wait, then proceed-without and say so), arm the cross-scope
   producer floor for image identity and CI correlation.
3. **Evidence load.** Load own-scope facts, repository facts, and manifest
   dependencies; loop until stable; expand OS-package advisories,
   scanner scopes, and resolved digests; load SSM host inventory
   cross-scope by instance for host-subject SBOM evidence; add language
   reachability and alert scoping.
4. **Scope recompute.** Re-derive only inside the claim stamp when
   possible; fall back to the full pass when rows fall outside it.
5. **Build and suppress.** Build the authorized findings — including
   host_sbom and host_inventory findings anchored on the cross-scope SSM
   host rows — and apply suppressions through one per-pass index.
6. **Write transaction.** Under the conflict-domain lock: diff
   suppressions, check fencing admission, upsert into the supports table —
   the only copy of a finding (stray fact writes are refused by a database
   trigger).
7. **Write-on-change guard.** An identical replay rewrites nothing; before
   the guard, every replay rewrote every row.
8. **Winners.** Reconcile the canonical winners table from the committed
   supports, keyed ticks instead of full resweeps where possible.
9. **Advisory groups.** Enqueue one group-projection intent per touched
   group after the writer commits, before holders fan out.
10. **Holder fan-out.** Reopen every holder scope: flag live items for
    replay, enqueue missing ones, reopen dead letters in full. State rides
    on the item so the continuation drains across passes.
11. **Asset dirty-trigger consumer (Stage 2A).** Producers coalesce per-asset
    invalidations into `supply_chain_impact_asset_dirty_triggers` (`dirty_version`).
    Multi-worker `FOR UPDATE SKIP LOCKED` consumers claim leases (`claim_owner`,
    `claim_until`), hand active assets to `fact_work_items` via
    `ReopenHolderDetailed` (running alongside `FindHolderScopes` until Stage 2B),
    defer `manifest_dependency`-only markers safely, back off transient failures
    via `claim_until`, and delete completed triggers with a lease-and-version
    CAS (`dirty_version = $2 AND claim_owner = $3`). The standalone v1
    `owner_scope_fill`, `stable_key_fill`, and `key_presence_fill` loops and
    the Gen-1 supports backfill with its readiness gate are deleted
    (#12921); the online `known_exploited` fill
    (`startKnownExploitedFillIfEnabled`) still runs beside the winners
    maintainer.
12. **Catalog/asset index cutover (Stage 2B-1, default-on).** Guarded behind
    default-true flags (`ESHU_SUPPLY_CHAIN_IMPACT_ASSET_INDEX_BACKFILL_ENABLED`,
    `ESHU_SUPPLY_CHAIN_IMPACT_ASSET_OWNED_EVALUATION_ENABLED`, and
    `ESHU_SUPPLY_CHAIN_IMPACT_VULN_INTEL_CUTOVER_ENABLED`; set any to `false` to
    opt out for rollback), a resumable WAL-paced
    backfill runs targeted `supply_chain_impact_owner_scope_fill_v2` attribution
    for non-derived `image:`, `scanner-worker:`, `scanner_worker:`,
    `sbom_attestation:`, and `sbom-attestation:` scopes (keeping `image://derived/`
    excluded), builds normalized `vuln_catalog_package_index`,
    `vuln_catalog_cpe_index`, `asset_dependency_keys`, and `asset_cpe_keys`
    tables, and schedules `asset_owned_eval_v1` dirty triggers until drained.
    Once every index marker, `owner_scope_fill_v2`, and backfill trigger drain
    converge (failing closed otherwise), `vuln-intel://` passes sync normalized
    catalog indexes and run set-based invalidation (across catalog indexes and
    `supply_chain_impact_winners_cve_owner_idx` for EPSS, KEV, suppression, and
    standalone CVE changes) into `supply_chain_impact_asset_dirty_triggers`,
    stopping global `vuln-intel://` holder fan-out and finding writes while
    owned asset passes evaluate their own findings.

## Where it waits

- Reducer queue claim and ack (crossed at entry).
- SBOM-attachment and producer waits (bounded, then proceed-without).
- Same-queue projection items (one per touched advisory group).
- Same-queue holder reopens (flagged live items, capped per pass with
  the remainder carried).
- Asset dirty-trigger queue (`supply_chain_impact_asset_dirty_triggers`
  `claim_until` lease and transient backoff window).
- Stage 2B-1 catalog/asset convergence gate
  (`supply_chain_impact_catalog_asset_index_not_ready` non-counting deferral
  until convergence completes).
- Winners single-owner lease and the shared commit lock (millisecond
  scale).

## What keeps it from exploding

Scoped re-derivation, the holder prefilter, identity gates that skip
metadata-only refreshes, in-flight narrowing, the write-on-change guard,
and keyed winners ticks — each caps one amplification point.

## Proof it is moving

- Statement-duration metrics per write statement and outcome.
- Supports rows by action, rekey outcomes, fan-out counters per holder.
- Retractions, truncations, supersedes with warnings.
- Scoped CVE counts and re-pend causes; enqueue-failure records.

Code: `go/internal/reducer/supplychain/core/`,
`go/internal/storage/postgres/supply_chain_impact_*.go`.
