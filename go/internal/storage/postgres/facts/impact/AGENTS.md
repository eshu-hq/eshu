# AGENTS.md — storage/postgres/facts/impact guidance

## Read first

1. `README.md` and `doc.go` in this directory.
2. (#8880) for the
   census, the per-index justification, and the measured plans.
3. `../../facts_active_supply_chain_impact.go` for the loader that runs the
   catalog.

## Invariants

- Keep the package a leaf: it renders SQL and runs none. Never import the
  parent `postgres` package.
- Every anchored statement reads `fact_records` only inside the MATERIALIZED
  `candidate` CTE, through its anchor. Do not inline the active-generation
  join into it: the planner misestimates that two-column join at one row and
  walks every active scope (ledger 8880-fixture-inlined-join-scope-walk-buffers:
  55,127 buffers for 80 rows). `file_repo_id` (#11990) is the sole exception:
  it runs a recursive loose index scan (`repo_scopes`) over
  `fact_records_jsts_reachability_repo_file_idx` to enumerate distinct
  `scope_id`s per `repo_id`, resolves each scope's single active generation in
  a MATERIALIZED `active_pairs` CTE, and probes the same index on all three
  leading columns (`payload->>'repo_id'`, `scope_id`, `generation_id`) so
  retained superseded generations are never scanned.
- `ProtectedStaticBranches()` must apply `scope.scope_id NOT LIKE 'image://derived/%'`
  to `file_repo_id` inside `active_pairs` via `fileRepoID(true)` rather than
  string-replacing the first `WHERE` clause (which belongs to the `repos` CTE).
- A key probe's literal kind list must equal or be a subset of its anchor's
  predicate list (`TestBranchKindsAreProvableByAnchors`).
- The guard statement and the JS/TS file branches repeat their index
  predicates byte for byte (`TestGuardPredicateMatchesIndex`). Edit
  `GuardPredicate` or `JSTSLanguagePredicate` only together with a new
  migration.
- Never edit a shipped migration. A new anchor is a new numbered migration
  holding one `CREATE INDEX CONCURRENTLY`, generated from `NewIndexes`
  (`TestNewIndexStatementsMatchMigrations`), plus the checksum manifest,
  ordered-name list, and golden digest pins in the parent and `migrations/`.
- Only a key probe with one bound list and no LIMIT may set `MaxListLength`: a
  chunked statement is exact only where a row answers to one list entry
  (`TestOnlyExactBranchesAreChunked`).
- Every key probe on `IndexVulnerabilityCVEV2` uses `MaxCVEIDsPerStatement`, one
  bound and one chunker whatever its kinds. It must stay below 172, the shortest
  list QA measured walking the advisory index. Plan every length up to a new value
  before raising it: 240 plans well and a 180-id tail does not. 172 comes from a
  cost comparison that moves with stored statistics, so it is not a fixed limit
  (`TestCVEProbeIsChunkedBelowThePlanFlip`,
  `TestSupplyChainImpactCVEBoundStaysBelowTheWalkLive`,
  (#9994)).
- `vulnerability_upstream_cve_id` reads KEV and EPSS only. Adding the cve,
  affected_package or affected_product kind is the #9914 widening, which needs its
  own budget measurement.
- Exactly one branch returns `vulnerability.suppression` and it is the only
  statement with a LIMIT (`TestExactlyOneBranchReturnsSuppressions`). Core
  evidence is never bounded.
- Deployment context (`environment`, `workload_id`, `service_id`) never
  becomes a discovery predicate, the guard included.
- A kind changes class only with a new census recorded in the evidence note.

## Verification

```bash
cd go && go test ./internal/storage/postgres/facts/impact -count=1
cd go && go test ./internal/storage/postgres -run 'SupplyChainImpact' -count=1
# live differential, budget, and plan proofs (disposable database):
ESHU_SUPPLY_CHAIN_IMPACT_EVIDENCE_PROOF_DSN=postgres://.../postgres \
ESHU_SUPPLY_CHAIN_IMPACT_EVIDENCE_PROOF_DISPOSABLE=1 \
  go test ./internal/storage/postgres -run 'TestSupplyChainImpactActiveEvidence' -count=1
```
