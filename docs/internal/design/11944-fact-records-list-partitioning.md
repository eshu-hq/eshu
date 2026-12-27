# Partition fact_records by LIST on immutable domain_family (#11944)

Status: Stage 2A, Stage 2A-2, Stage 2B PR1, and Stage 2B PR2a landed
(`go/internal/facts/domain_family.go` 100% live-census mapping, instantaneous
additive migration `go/internal/storage/postgres/migrations/506_fact_records_domain_family_additive.sql`,
live PG18 Go↔SQL parity proof, and all five production `fact_records` writers
dual-writing `domain_family` appended last with fail-closed
`DomainFamilyForFactKind` binding — ASCII-only Go/SQL trim parity, dynamic
`AllFactKindDomainFamilies` parity, same-family `DO UPDATE` preservation,
cross-family `23514`, and zero-row unmapped-kind failure proven on live
PG18); Stage 2B online backfill, coordinated `eshu-api` + `eshu/go`
composite-PK rollout, partitioned `fact_records` DDL, and production cutover
follow in subsequent PRs.

**Partition `fact_records` into 8 deterministic `LIST (domain_family)` leaves
backed by a fail-closed `fact_kind -> domain_family` mapping, composite primary
key `(domain_family, fact_id)`, PostgreSQL 18 `ON ONLY` + per-partition
`CREATE INDEX CONCURRENTLY` + `ATTACH PARTITION` index parity, and an
offline-verified shadow-table cutover with bidirectional `EXCEPT ALL = 0 / 0`
row equivalence.**

## Context

`fact_records` (`go/internal/storage/postgres/schema_fact_records.go`) is
currently a single unpartitioned table holding every Eshu collector fact,
code-graph entity, vulnerability advisory, cloud resource, incident record, and
reducer-derived finding under one heap and one global primary key (`fact_id`).
More than two dozen domain-specific partial indexes live on that single table
(`schema_fact_records.go`, `schema_fact_records_code_flow_indexes.go`,
`schema_fact_records_documentation.go`, `schema_fact_records_vulnerability_indexes.go`,
`schema_fact_records_supply_chain_impact_indexes.go`,
`schema_fact_records_incident*_indexes.go`,
`schema_fact_records_terraform_backends.go`, `schema_fact_records_crossplane.go`).

At hosted-growth scale, keeping all fact families in one unpartitioned relation
creates three compounding bottlenecks:

1. **Autovacuum and bloat coupling:** High-churn families (code reindexes,
   reducer derived search documents, vulnerability feed updates) trigger vacuum
   and bloat across cold families sharing the same heap.
2. **Global index maintenance overhead:** Every insert checks predicates for
   every partial index registered on `fact_records`, and shared indexes
   (`fact_records_scope_generation_idx`, `fact_records_collector_status_active_idx`,
   `fact_records_pkey`) grow with the union of all families.
3. **Retention and operational blast radius:** Generation retention deletes and
   schema/index maintenance contend on one global relation rather than
   family-isolated leaves.

Issue #4044 established that partitioning must be triggered by measured growth
pressure and proven with migration parity before rollout. This ADR locks the
Stage 2 implementation contract so the migration, Go writer/reader updates, and
live Postgres proof can be executed without design ambiguity.

## Options

| Option | Cost and operational risk | Verdict |
| --- | --- | --- |
| Keep unpartitioned `fact_records` with partial indexes | Zero migration work; autovacuum, shared B-tree depth, and retention contention scale with total cross-domain corpus size. | Rejected for hosted-growth beyond #4044 trigger. |
| `HASH (scope_id)` partitioning (like `eshu_search_index_terms`) | Breaks monorepo isolation (one giant repo hashes to one hot leaf); still attaches every domain's partial index to every hash leaf; cross-scope domain queries (vulnerabilities, supply chain, cloud inventory) fan out across all 64 leaves. | Rejected — wrong access and churn axis for facts. |
| `RANGE (ingested_at)` time partitioning | Does not align with active-generation reads (`ingestion_scopes.active_generation_id`); active scopes span arbitrary ages, preventing partition pruning and retention `DROP PARTITION`. | Rejected — poor pruning for active-generation model. |
| **`LIST (domain_family)` across 8 fixed domain families** | Requires adding immutable `domain_family TEXT NOT NULL`, changing PK to `(domain_family, fact_id)`, auditing residual FKs, and running a shadow-table cutover. Isolates partial indexes and vacuum per family; enables 1-leaf pruning on every domain-scoped read and reducer scan. | **Chosen.** |

```mermaid
flowchart TD
    Write["Fact Envelope (fact_kind)"] --> Map["DomainFamilyForFactKind(fact_kind) [fail-closed]"]
    Map -->|unmapped| Reject["Reject Write / CHECK Violation"]
    Map -->|mapped| Parent["fact_records (PARTITION BY LIST (domain_family))"]
    Parent --> P1["fact_records_code"]
    Parent --> P2["fact_records_documentation"]
    Parent --> P3["fact_records_cloud_infra"]
    Parent --> P4["fact_records_identity_secrets"]
    Parent --> P5["fact_records_kubernetes_runtime"]
    Parent --> P6["fact_records_supply_chain"]
    Parent --> P7["fact_records_operations"]
    Parent --> P8["fact_records_reducer_derived"]
```

## Decision

### 1. Eight-family `domain_family` mapping and fail-closed guard

Add `domain_family TEXT NOT NULL` to `fact_records` and partition `fact_records`
by `LIST (domain_family)` into exactly **8** leaf partitions with **no
`DEFAULT` partition**:

| `domain_family` | Leaf table | Fact-kind ownership (registered + legacy) |
| --- | --- | --- |
| `code` | `fact_records_code` | `repository`, `file`, `fileFact`, `content`, `content_entity`, `parsed_file_data`, `shared_followup` (Git repository collector follow-up trigger marker, `eshu-collector-git` (`go/internal/collector/gitsatellite/contract.go`)), `code_taint_evidence`, `code_interproc_evidence`, `code_dataflow_function`, `codeowners.*`, `config_key_divergence`, `ref_overlay.*`, `submodule.*`, `runtime_declaration.*`, `semantic.code_hint` |
| `documentation` | `fact_records_documentation` | `documentation_*`, `semantic.documentation_observation` |
| `cloud_infra` | `fact_records_cloud_infra` | Non-IAM `aws_*`, `azure_*`, non-IAM `gcp_*`, `cloud_*` (`cloud_security_finding`, `cloud_resource_vulnerability_posture`, `cloud_trusted_advisor_*`), `cloudflare_*`, `ec2_instance_posture`, `rds_instance_posture`, `s3_bucket_posture`, `terraform_state_*`, `crossplane_*`, `collector-aws-cloud.record`, `collector-aws-cloud.snapshot`, `collector-aws-cloud.warning` |
| `identity_secrets` | `fact_records_identity_secrets` | `aws_iam_*`, `gcp_iam_*`, `eks_irsa_annotation`, `eks_pod_identity_association`, `k8s_*`, `s3_external_principal_grant`, `secrets_iam_*`, `vault_*` |
| `kubernetes_runtime` | `fact_records_kubernetes_runtime` | `kubernetes_live.*`, `oci_registry.*`, `ci.*` |
| `supply_chain` | `fact_records_supply_chain` | `vulnerability.*`, `sbom.*`, `attestation.*`, `package_registry.*`, `scanner_worker.*`, `security_alert.*` |
| `operations` | `fact_records_operations` | `incident.*`, `incident_routing.*`, `change.*`, `work_item.*`, `observability.*`, `service_catalog.*` |
| `reducer_derived` | `fact_records_reducer_derived` | All `reducer_*` derived facts (including `reducer_eshu_search_document`, `reducer_supply_chain_impact_finding`, `reducer_package_*`, `reducer_*_drift_finding`, `reducer_cloud_asset_resolution`) |

**Immutability and fail-closed invariants:**

1. One canonical Go resolver `facts.DomainFamilyForFactKind(kind string) (string, error)`
   (returning `facts.ErrUnknownFactDomainFamily` on blank or unmapped kinds;
   landed in Stage 2A and completed to 100% live-census coverage in Stage 2B PR1
   at `go/internal/facts/domain_family.go`) and one mirrored SQL `IMMUTABLE`
   helper `fact_domain_family(kind TEXT)` (landed in Stage 2B PR1 migration
   `go/internal/storage/postgres/migrations/506_fact_records_domain_family_additive.sql`)
   own the closed 266-kind mapping. Unit contract tests
   (`go/internal/facts/domain_family_test.go`) verify 100% exhaustiveness
   against `FactKindRegistry()` (225 registered kinds) and all 41 documented
   legacy, satellite, and unregistered kinds (`fileFact`, `repositoryFact`,
   `content`, `content_entity`, `content_entityFact`, `parsed_file_data`,
   `shared_followup` — Git repository collector follow-up trigger marker in
   `eshu-collector-git` (`go/internal/collector/gitsatellite/contract.go`), `code_*`,
   `crossplane_*`, `collector-aws-cloud.{record,snapshot,warning}`,
   `reducer_eshu_search_document`, and unregistered `reducer_*` kinds). A live
   PostgreSQL 18 proof
   (`go/internal/storage/postgres/fact_domain_family_sql_live_test.go`) asserts
   100% Go↔SQL parity across all 266 mapped kinds and fail-closed rejection on
   blank, NULL, and unknown kinds.
2. **Fail-closed on unknown kind:** Both Go writers and SQL `fact_domain_family`
   return an error (`ErrUnknownFactDomainFamily`) / `RAISE EXCEPTION` (SQLSTATE
   `22023`) for any NULL, blank, or unmapped `fact_kind`. Because no `DEFAULT`
   partition exists, Postgres also rejects any row whose `domain_family` does
   not match one of the 8 lists.
3. **Completed `2026-12-15` full standby census (`188/188` = `100%` mapped):**
   Following the earlier Wave 5A `pg_stats` MCV sample (`48` MCVs), the full
   standby census on `2026-12-15` scanned all `45,712,443` rows (`188` distinct
   `fact_kind` values):
   - `185/188` live kinds were already covered by Stage 2A + Stage 2A-2
     (including `shared_followup` -> `code`).
   - The **only** `3` unmapped live kinds were `collector-aws-cloud.record`
     (`504,294` rows), `collector-aws-cloud.snapshot` (`306` rows), and
     `collector-aws-cloud.warning` (`98` rows) — actively emitted
     (`max observed_at = 2026-12-15T17:34:39Z`) by the extracted
     `eshu-collector-aws-cloud` satellite.
   - Mapping those 3 `collector-aws-cloud.*` kinds to `cloud_infra` in Stage 2B
     PR1 closes the rare-kind census gate at **`188/188` (`100%`)** of distinct
     live `fact_kind` values across all `45,712,443` rows (`0` unmapped live
     kinds remain).
   - Closed 266-kind contract distribution across the 8 fixed families:
     `code` = 21 (8 registered + 13 legacy/unregistered),
     `documentation` = 9 (9 registered),
     `cloud_infra` = 58 (48 registered + 7 legacy `crossplane_*` + 3 satellite `collector-aws-cloud.*`),
     `identity_secrets` = 30 (30 registered),
     `kubernetes_runtime` = 35 (35 registered),
     `supply_chain` = 35 (35 registered),
     `operations` = 51 (51 registered),
     `reducer_derived` = 27 (9 registered + 18 unregistered).
4. **Immutable mapping guard and instantaneous Stage 2B PR1 additive DDL:**
   Stage 2B PR1 (`go/internal/storage/postgres/migrations/506_fact_records_domain_family_additive.sql`)
   installs `fact_domain_family(TEXT)` (`IMMUTABLE`), adds nullable
   `domain_family TEXT` (`ADD COLUMN IF NOT EXISTS`), and attaches
   `fact_records_domain_family_matches_kind_chk` as
   `CHECK (domain_family IS NULL OR domain_family = fact_domain_family(fact_kind)) NOT VALID`.
   All three statements are metadata-only (zero bulk `UPDATE` over 45.7M rows,
   safe for pre-sync rollout), immediately reject mismatched or unknown non-null
   writes, and preserve 100% compatibility with existing binaries writing `NULL`
   until online backfill, `NOT NULL` / `VALIDATE CONSTRAINT`, and composite-PK
   cutover tighten the guard to `CHECK (domain_family = fact_domain_family(fact_kind))`.
   Changing a kind's assigned family after release remains forbidden without an
   explicit data migration.

### 2. Primary key and foreign-key contract

PostgreSQL requires every `PRIMARY KEY` and `UNIQUE` constraint on a
partitioned table to include the partition key:

- Primary key becomes `PRIMARY KEY (domain_family, fact_id)`.
- `fact_id` remains globally unique by deterministic producer construction.
- Any `ON CONFLICT (fact_id)` upsert in Go writers must update to
  `ON CONFLICT (domain_family, fact_id)` and include `domain_family` in every
  `INSERT` column list.
- Residual foreign keys referencing `fact_records(fact_id)` must be audited and
  dropped (following `#7420`, which already removed key-sidecar FKs) or
  converted to `(domain_family, fact_id)` before cutover; PostgreSQL cannot
  swap or drop a parent relation with live inbound FKs to `(fact_id)`.
- **Verified Stage 2B composite-PK plumbing inventory (pre-DDL gate):**
  - **`eshu-api` (sibling repository):** **19** `grants.go` 17-column
    `fact_records` `SELECT` manifests, **21** `003_fact_records.sql` SHA-256
    pin tests (16 package grant pin tests + 5 findings-read grant pin tests),
    and the `supplywrite` package (`ON CONFLICT (fact_id)` upsert plus `probe`
    boot-time single-column `indnkeyatts = 1` arbiter check on
    `fact_records(fact_id)` that would fail boot with `VerdictIncompatible`
    without coordinated rollout).
  - **`eshu/go`:** **5** production `fact_records` `ON CONFLICT (fact_id)`
    writers (`reducer/eshusearch/eshu_search_document_writer_queries.go`,
    `reducer/factwrite/batch_insert.go`,
    `reducer/factwrite/batch_insert_versioned.go`,
    `reducer/factwrite/single_insert.go`, `storage/postgres/facts_streaming.go` —
    excluding 2 sidecar-table writers on
    `relationship_reference_candidate_keys` and
    `supply_chain_impact_finding_supports`), plus **34** non-test `.go` files
    referencing `fact_records` + `fact_id` without `fact_kind`.

### 3. PG18 `ON ONLY` + per-partition `CONCURRENTLY` + `ATTACH PARTITION` parity

All shared parent indexes (`fact_records_scope_generation_idx`,
`fact_records_collector_status_active_idx`) and future cross-family indexes
follow PostgreSQL 18's lock-minimal partitioned-index protocol on live upgrades
while maintaining byte-identical catalog parity with fresh bootstrap installs:

1. **Parent shell index (metadata only, no leaf scans):**
   `CREATE INDEX IF NOT EXISTS fact_records_scope_generation_idx ON ONLY fact_records (scope_id, generation_id, fact_kind, observed_at DESC);`
2. **Per-leaf non-blocking build (outside transaction block):**
   For each of the 8 leaves `f`:
   `CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_records_<f>_scope_generation_idx ON fact_records_<f> (scope_id, generation_id, fact_kind, observed_at DESC);`
3. **Partition attach (short metadata lock per leaf):**
   `ALTER INDEX fact_records_scope_generation_idx ATTACH PARTITION fact_records_<f>_scope_generation_idx;`
4. **Family-only partial indexes stay leaf-local:** Domain-specific partial
   indexes (for example, `fact_records_code_flow_repo_idx`,
   `fact_records_framework_routes_repo_path_idx`, vulnerability and incident
   indexes, Terraform backend and Crossplane indexes) are created directly on
   their single owning leaf (`fact_records_code`, `fact_records_supply_chain`,
   `fact_records_operations`, `fact_records_cloud_infra`), eliminating dead
   index hooks on the other 7 partitions.
5. **Bootstrap parity:** Fresh installs create the identical parent + 8 leaves +
   attached parent indexes + leaf-local partial indexes so schema-parity tests
   pass identically on fresh and migrated databases.

### 4. Shadow-table `EXCEPT ALL = 0 / 0` cutover protocol

PostgreSQL cannot convert an existing regular table (`relkind = 'r'`) into a
partitioned parent (`relkind = 'p'`) in place. Live cutover follows the proven
`039a_partition_eshu_search_index_terms.sql` shadow-swap protocol:

1. **Idempotency check:** Inspect `pg_class.relkind` for `fact_records`. Exit
   cleanly if already `'p'` (dropping any stale shadow remnants); abort if not
   `'r'`.
2. **Build shadow parent + 8 leaves:** Create `fact_records_shadow` partitioned
   by `LIST (domain_family)` with all 8 `fact_records_shadow_<family>` leaves,
   composite PK `(domain_family, fact_id)`, `CHECK (domain_family = fact_domain_family(fact_kind))`,
   and the exact parent triggers (including container-image identity guards).
3. **Ordered backfill:** Copy all rows from `fact_records` into
   `fact_records_shadow` computing `domain_family := fact_domain_family(fact_kind)`
   ordered by `(domain_family, scope_id, generation_id, fact_id)`. Any unmapped
   `fact_kind` aborts immediately before touching live traffic.
4. **Build shadow indexes:** Build shared and leaf-local indexes on the shadow
   leaves before taking the cutover lock so lock hold time is independent of
   index build duration.
5. **Quiesced bidirectional `EXCEPT ALL = 0 / 0` proof:** Take
   `LOCK TABLE fact_records IN SHARE MODE` (blocking concurrent writers while
   preserving reads) and verify **both directions** of multiset difference:
   - `live_only = COUNT(SELECT <all_live_cols> FROM fact_records EXCEPT ALL SELECT <all_live_cols> FROM fact_records_shadow)` must equal `0`.
   - `shadow_only = COUNT(SELECT <all_live_cols> FROM fact_records_shadow EXCEPT ALL SELECT <all_live_cols> FROM fact_records)` must equal `0`.
   - If `live_only <> 0 OR shadow_only <> 0`, `RAISE EXCEPTION` and roll back
     with zero mutation to `fact_records`; retry when writers are quiesced.
6. **Atomic swap:** Rename `fact_records` (and its PK constraint) to
   `fact_records_unpartitioned`, rename `fact_records_shadow` to
   `fact_records`, rename all 8 leaf tables and indexes to canonical names,
   re-verify `relkind = 'p'` and leaf count `= 8`, then `DROP TABLE fact_records_unpartitioned`.

## Consequences

### Good

- Each domain family gets independent autovacuum cadence, heap locality, and
  leaf-local partial indexes (zero cross-family partial-index checks on insert).
- Domain-scoped queries carrying `domain_family = $1` (or an explicit
  `domain_family IN (...)` derived from `fact_kind`) prune 7 of 8 partitions at
  plan time.
- Generation retention deletes and index rebuilds isolate per-family I/O.
- Fail-closed mapping + bidirectional `EXCEPT ALL = 0 / 0` makes silent row
  loss or unclassified-kind drift structurally impossible.

### Bad

- Every `fact_records` writer (`INSERT ... ON CONFLICT`) and single-row
  `fact_id` lookup/delete must supply `domain_family` (or accept an 8-leaf
  index probe when `domain_family` is omitted).
- Live cutover requires a bounded writer-quiesce window for the final
  `SHARE MODE` lock and `EXCEPT ALL` verification; very large deployments need
  pre-cutover retention cleanup (#8231) to keep the window short.
- Adding a new `fact_kind` requires registering its `domain_family` in the
  same PR (enforced by CI contract test); unmapped kinds fail closed.

## Implementation plan (Stage 2 follow-up)

- **Contracts (`go/internal/facts/`, Stage 2A + Stage 2A-2 + Stage 2B PR1 landed):**
  `DomainFamily` type, 8 constants, `ErrUnknownFactDomainFamily`,
  `DomainFamilyForFactKind`, and exhaustiveness/boundary/fail-closed tests
  covering all 225 registered entries in `fact_kind_registry.generated.go` and
  all 41 documented legacy/satellite/unregistered kinds (including
  `shared_followup` -> `code` and `collector-aws-cloud.{record,snapshot,warning}`
  -> `cloud_infra`).
- **Schema & migration (`go/internal/storage/postgres/`):**
  - **Stage 2B PR1 (landed):** Instantaneous additive migration
    `go/internal/storage/postgres/migrations/506_fact_records_domain_family_additive.sql`
    adds immutable `fact_domain_family(TEXT)`, nullable
    `fact_records.domain_family TEXT`, and
    `fact_records_domain_family_matches_kind_chk` (`NOT VALID`), proven by live
    PG18 Go↔SQL parity test
    `go/internal/storage/postgres/fact_domain_family_sql_live_test.go`.
  - **Stage 2B follow-up PRs (deferred):** Online chunked `domain_family`
    backfill, coordinated `eshu-api` + `eshu/go` composite-PK writer rollout,
    partitioned `schema_fact_records.go` bootstrap + leaf-local partial indexes,
    and shadow-table migration + PG18 `ON ONLY` / `CONCURRENTLY` /
    `ATTACH PARTITION` index applier.
  - Avoid: never add a `DEFAULT` partition, never run a bulk `UPDATE fact_records`
    inside a migration, never use `CREATE INDEX` without `ON ONLY` +
    `CONCURRENTLY` on live upgrades, never skip either leg of bidirectional
    `EXCEPT ALL`.
- **Writers & readers:** Thread `domain_family` into `fact_records` inserts,
  `ON CONFLICT (domain_family, fact_id)` upserts, and hot read predicates for
  1-leaf partition pruning.
- **3 AM operator telemetry:** Reuse existing Postgres query-stage spans and
  add partition-level leaf size / dead-tuple visibility to Postgres hygiene
  diagnostics; cutover logs report per-family row counts, `live_only=0`,
  `shadow_only=0`, lock wait duration, and total swap duration.

## Acceptance criteria

- [x] Go exhaustiveness test proves 100% of registered + documented legacy +
      satellite `fact_kind` values (all 266 mapped kinds, including
      `shared_followup` -> `code` and `collector-aws-cloud.{record,snapshot,warning}`
      -> `cloud_infra`) map to one of the 8 families in
      `facts.DomainFamilyForFactKind` and unknown/blank kinds fail closed
      (Stage 2A + Stage 2A-2 + Stage 2B PR1).
- [x] Full standby census (`2026-12-15`, `45,712,443` rows, `188` distinct
      kinds) resolved `188/188` (`100%`) live kinds, additive migration
      `go/internal/storage/postgres/migrations/506_fact_records_domain_family_additive.sql`
      landed (`fact_domain_family`, nullable `domain_family`, `NOT VALID`
      `CHECK` guard), and live PG18 proof verified 100% Go↔SQL parity and
      constraint enforcement (Stage 2B PR1).
- [ ] Online chunked `domain_family` backfill plus coordinated `eshu-api` (19
      `grants.go` manifests, 21 pin tests, `supplywrite` + `probe.go` arbiter
      check) and `eshu/go` (5 `ON CONFLICT` writers, 34 `fact_id`-only
      readers/references) composite-PK updates land (Stage 2B PR2/PR3).
- [ ] Live Postgres 18 test proves fresh bootstrap and migrated unpartitioned
      databases converge to identical `pg_inherits`, `pg_constraint`, and
      `pg_index` parity across all 8 leaves.
- [ ] Live Postgres 18 test proves shadow cutover passes on `0 / 0`
      bidirectional `EXCEPT ALL` and aborts cleanly with zero live mutation
      when a concurrent write introduces a row diff.
- [ ] `EXPLAIN` live tests prove `domain_family = $1` queries prune to exactly
      1 of 8 leaf partitions (`Subplans Removed: 7` / single leaf scan).
- [ ] Existing `fact_records` writer, retention, and container-image cutover
      suites pass under `-race` on PostgreSQL 18.

<details>
<summary>Evidence and measurements</summary>

- Current `fact_records` schema and partial index inventory inspected at
  `go/internal/storage/postgres/schema_fact_records.go` and sibling
  `schema_fact_records_*.go` files on branch
  `perf/11944-search-stopwords-and-partition-adr`.
- Fact-kind taxonomy verified against
  `go/internal/facts/fact_kind_registry.generated.go` (180+ registered kinds)
  plus legacy core kinds referenced in `go/internal/facts/delta_union_file_path_test.go`
  and `go/internal/reducer/eshusearch/eshu_search_document_domain.go`.
- Shadow-table bidirectional `EXCEPT ALL` cutover precedent verified in
  `go/internal/storage/postgres/migrations/039a_partition_eshu_search_index_terms.sql`.
- Residual inbound FK status checked via `rg "REFERENCES fact_records" go/internal/storage/postgres/`
  (key-sidecar FKs already dropped under `#7420`).

</details>
