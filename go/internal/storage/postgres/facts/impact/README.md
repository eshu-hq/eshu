# storage/postgres/facts/impact

The supply-chain impact active-evidence branch catalog.

`FactStore.ListActiveSupplyChainImpactFacts` used to run one statement that
OR-ed about thirty identity arms over 21 fact kinds and paged it 500 rows at a
time. Postgres could not use an index for that disjunction, so every page
walked every active generation's facts and detoasted every `file` payload.
On the hosted corpus one npm page read 13.9 million buffers.

This package generates the replacement from one table:

| Piece | What it is |
| --- | --- |
| `Kinds()` | The 22 scanned kinds (the retired 21 plus `reducer_kubernetes_correlation`, #13543), each with a class and the census row that justified it. |
| `Branches()` | One id-resolution statement per (kind group, key) or per bounded kind, with its anchor index, bind order, and the inputs that gate it. |
| `NewIndexes()` | The 14 anchors the v1 baseline (`001_baseline.sql`) creates, one `CREATE INDEX` statement per anchor. |
| `GuardPredicate()` | The foreign-key guard: growth and file rows that carry a key their branch does not probe. |
| `ScopeResolutionSQL`, `PayloadPageSQL`, `PayloadPageOrderedSQL` | The repository-to-scope resolution, the single-family composite primary-key payload page (`domain_family = $2 AND fact_id = ANY($1::text[])`), and the same page in byte order, which the loader streams into the file-evidence fold one row at a time. |

## How one load runs

1. Resolve `RepositoryIDs` and `FileRepositoryIDs` to active `(scope_id,
   active_generation_id)` pairs (`ScopeResolutionSQL`).
2. Run every branch whose gating lists are non-empty. Every anchored statement
   derives its `fact.domain_family` LIST-partition pruning predicate from
   `facts.DomainFamilyForFactKind`, reads `fact_records` through its
   anchor only (a MATERIALIZED `candidate` CTE), applies the pre-
   active-generation join once per distinct pair (a MATERIALIZED `active` CTE),
   and returns `(fact_id, fact_kind)`.
   `file_repo_id` is the sole exception: it walks distinct scopes via
   a recursive loose index scan (`repo_scopes`) over
   `fact_records_jsts_reachability_repo_file_idx` (with `fact.domain_family = 'code'`
   on all three `fact_records` subqueries), resolves each scope's active
   generation in a MATERIALIZED `active_pairs` CTE, and probes the same index
   on `(payload->>'repo_id', scope_id, generation_id)` so retained superseded
   generations are never scanned. A branch with a `MaxListLength` runs once per
   chunk of its list.
3. Dedupe the IDs, sort core and suppression IDs by byte order, keep the first
   `cap` suppressions and report truncation past it.
4. Fetch payloads in 500-ID logical pages grouped by `domain_family` over the
   composite primary key `(domain_family, fact_id)` so PG18 prunes to one leaf
   partition under both `auto` and `force_generic_plan`, then page the canonical
   identity stream with its own cursor. All of it runs in one read-only
   repeatable-read snapshot on the primary.
   Rollout precondition: `/readyz` requires the `001_baseline.sql`
   partition cutover (`domain_family TEXT NOT NULL` over
   the 8-leaf LIST-partitioned `fact_records` table, zero `NULL` rows; see
   `schema_bootstrap_files_test.go` and `fact_key_partition_index_schema_test.go`),
   so pre-baseline unbackfilled schemas cannot pass readiness for this binary.

## Classes

- Growth (vulnerability catalog, registry, SBOM, OCI, CI/CD, consumption,
  provider alerts, Kubernetes correlation): one key probe per
  contract-carried key. A key the contract never carries is a guard cell.
  `reducer_kubernetes_correlation` probes `source_digest` on
  `fact_records_kubernetes_correlation_image_lookup_idx` (#13543).
  Ambiguous decisions store `source_digest=""` with the candidate set in
  `candidate_source_digests`; that array arm is gated to the kind and has
  no probe, so ambiguous rows load through the guard for
  missing-evidence reporting while attribution stays fail-closed in the
  evaluator. Serving them in production needs the guard index rebuilt
  with the new kind's `WHEN` arm (a migrations change, tracked outside
  this package).
  Every key probe on `cve_lookup_v2`, today `vulnerability_cve_id` and
  `vulnerability_upstream_cve_id`, binds at most `MaxCVEIDsPerStatement` (120)
  ids per statement. The upstream probe is a second probe on
  the cve key for the CVEs distro records name, limited to KEV and EPSS. On
  QA a custom plan on that key walks the whole advisory index at 172 to 199
  ids and from 389, and a list's last statement can be any length up to the
  bound, so the bound sits below 172. Every length to 120 was measured on
  the key probe with QA's statistics of 2026-11-04; the evidence notes say
  what moves that and how to re-check. See
   and
- Bounded (suppression, platform materialization, workload identity,
  service catalog): one statement per kind evaluates every applicable arm
  over a kind-partial anchor. The suppression statement also reads the upstream
  list against `scope.cve_id`, whole and unchunked, because it carries the LIMIT.
- File: the JS/TS `repo_id` probe and the resolved-scope probe; every other
  file cell is a guard cell (`codegraph/v1.File` carries none of them).

A kind changes class only with a new census. The census and the per-index
justification live in.

## Exactness

The scope-row arms of the old predicate (`scope.source_key`,
`scope.payload->>'repo_id'`, `scope.payload->>'id'`) render as
`fact.scope_id = ANY(resolved scopes)`: for a row the active-generation join
admits, `scope` is the row's own scope, and the resolution reads the same
snapshot. Every other arm is the old text.

## Telemetry

Branch names are the closed `branch` label of
`eshu_dp_supply_chain_impact_active_evidence_branch_seconds` and
`eshu_dp_supply_chain_impact_active_evidence_branch_rows_total`, with
`scope_resolution`, `payload_page`, `identity`, and `file_fold`.
`eshu_dp_supply_chain_impact_active_evidence_payload_bytes` records the raw
payload bytes a payload-reading statement read, under the same label.
Guard rows also count on
`eshu_dp_supply_chain_impact_active_evidence_foreign_key_guard_rows_total`
and log a WARN line naming the drifted kinds.
