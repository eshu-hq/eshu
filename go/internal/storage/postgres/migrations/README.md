# internal/storage/postgres/migrations

The embedded Postgres bootstrap SQL files (`*.sql`) plus the Go leaf that
owns their `//go:embed` and ordering: `Definition`, `BootstrapDefinitions`,
and `Checksum`.

## Why this package exists

Before #6693 D2, root's `schema.go` carried `//go:embed migrations/*.sql`
even though the files it embeds live one directory away. That split the
migration content from the code that reads it. This leaf collapses the two:
the `.sql` files and the embed directive that reads them are one package, so
the directory is the single source of truth root already documented it as.

## Exported surface

- `Definition` -- one ordered bootstrap SQL payload: `Name`, `Path`, `SQL`,
  plus `Variant` and `FullChecksum` for the deferred-content-search-index
  variant (root's `BootstrapDefinitionsWithoutContentSearchIndexes` sets
  these; most callers leave them zero).
- `BootstrapDefinitions()` -- reads every `*.sql` file from the embed,
  derives `Name` by stripping the `NNN_` prefix and `.sql` suffix, and
  returns them sorted by `Path`. Files without an `NNN_` prefix are skipped.
- `Checksum(statement)` -- sha256 hex digest of a migration statement, the
  value recorded in the `eshu_schema_migrations` ledger's `checksum_sha256`
  column.
- `CloudResourceOwnerSearch*` -- single-source migration 447 expression helpers.

## Invariants

- **Never edit a shipped `.sql` file, for any reason, once it has merged.**
  Widen or fix behavior through a new migration instead. `#7002`:
  `093_cross_scope_completion_queue.sql` shipped, was edited in place twice
  (`#6785`, then `#6923`) to widen a `CHECK` constraint and a trigger's `WHEN`
  list, and both edits broke `applyTrackedDefinitions`'s checksum guard for
  every database that had already recorded 093 -- including a stuck QA
  rollout. `093` was restored to its originally shipped bytes; `112` and `120`
  are the correct pattern for that same widening (a new file, guarded by
  `pg_get_constraintdef`/`pg_get_triggerdef` `NOT LIKE` checks, that converges
  an existing database once and no-ops on every boot after). `112` and `120`
  are themselves now shipped and must never be edited either, including to
  "fix" the fresh-bootstrap comment at their own top: a fresh bootstrap runs
  `093` (original) then every later `.sql` file in path order, so the current
  full domain list lives in whichever upgrade file was added last (`120`
  today) -- see `checksum_alias.go` for the narrow,
  (path, variant)-scoped exceptions that let already-applied databases from
  the `#6785`/`#6923` window keep working (093, full variant) and that let
  pre-`#8028` deferred installs keep working (004, deferred variant: `#8028`
  edited the deferred Go constant in place, not the shipped `.sql` file, so
  the per-file manifest below stayed green -- the deferred-definition pin in
  root's `bootstrap_deferred_checksum_test.go` is the CI catch for that
  class), and
  `../cross_scope_completion_schema_test.go`'s
  `TestCrossScopeCompletionSchemaCoversCatalogDomainsExactly` for the test
  that must track whichever file is current.
- `Path` stays exactly `go/internal/storage/postgres/migrations/<file>.sql`.
  The migration tracker (`schema_bootstrap_lock.go` in root) keys applied
  migrations by `path + variant + checksum_sha256`, so any change to `Name`,
  `Path`, `SQL`, or definition order makes bootstrap try to re-apply or
  diverge on migrations already applied to an existing database. See
  `embed_invariant_test.go`'s golden digest and
  `migration_checksum_manifest_test.go`'s per-file manifest (the latter names
  the exact file when one drifts or is deleted).
- The embed pattern is `*.sql` only. `embed.go`, `doc.go`, and
  `README.md` must never appear as definitions.
- No `.sql` file in this directory is added, removed, renamed, or edited by
  this package split -- the split only moves where the embed directive
  lives.
- Root's `BootstrapDefinitionsWithoutContentSearchIndexes` stays in root: it
  needs the content store's deferred DDL, which this leaf does not own.

## Catalog-only column and storage-parameter migrations

Migrations 148 (`delta_baseline_commit_sha`, #7319), 149
(`projection_write_started_at`, #7389), and 210
(`delta_union_base_commit_sha`, #8780) each add one nullable
`scope_generations` column with no default, backfill, CHECK, or index, so
`ADD COLUMN` changes only the catalog and its ACCESS EXCLUSIVE lock is bounded
by the runner's lock_timeout and retry. Migration 150 sets
`scope_generations` `fillfactor = 90` (SHARE UPDATE EXCLUSIVE, catalog-only):
existing pages are not rewritten, and new pages keep the free space that makes
the #7389 write-start marker a HOT update. Migration 237 sets `content_files`
`fillfactor = 50` (SHARE UPDATE EXCLUSIVE, catalog-only) for the same reason:
the #8950 metadata-only rewrite (lineage columns only) stays HOT on the new
pages. Existing pages turn over as generations rewrite them, so the heap grows
toward about 2x heap-alone while TOAST and the indexes stay flat. Keep each of
these a single statement; see (#7389) and (#8950). Migration 245 (#9320) adds
the nullable `shared_projection_intents.reopened_at` column the same way: no
default, backfill, CHECK, or index, one statement.
Migration 279 (#9975) sets `fact_records` `autovacuum_vacuum_scale_factor = 0.02`
and `autovacuum_vacuum_insert_scale_factor = 0.05` in one catalog-only ALTER
(SHARE UPDATE EXCLUSIVE, no rewrite), so autovacuum fires on this table's churn
rather than on 20% of 102M rows. It carries no cost, toast, or analyze
parameters. The ALTER cancels a running ordinary autovacuum of `fact_records`
after `deadlock_timeout` instead of waiting for it (an anti-wraparound vacuum,
a manual VACUUM or ANALYZE, or a session holding a conflicting lock makes it
wait), so a replay or any other DDL on that table restarts a
vacuum that is still running. Before a roll, check `pg_locks` for a granted
`ShareUpdateExclusiveLock` on `fact_records` held by another pid: without
`pg_read_all_stats` that row shows a NULL `backend_type`, and
`pg_stat_progress_vacuum` filtered by the table returns nothing, so treat the
NULL-typed row as a running vacuum.
See (#9975) for the measured first-vacuum cost, the read-replica `503` risk,
and the stop procedure.

## Keep table-locking DDL and bulk DML in separate files (#7961)

The migrator sends each file as one message (except the grandfathered 169,
phased since #7946: see the deployment note below), and PostgreSQL runs a
multi-statement message as one implicit transaction. A lock that an early
statement takes is held until the last statement commits. Do not put
table-locking DDL on an existing table in the same file as bulk DML. Put the
DDL in one migration and the backfill in the next, as 126 and 127 do.

Every migration must also stay re-runnable: the local supervisor re-applies
every definition on each start, with no ledger. For a new table, use the
split form: the table and its indexes with `IF NOT EXISTS` in migration N, and
the idempotent seed or backfill in migration N+1. Do not write a plain
`CREATE TABLE` to earn the exemption below. It is not re-runnable and fails on
the second local start.

234 and 235 (#8833 ruling-3) are the split form for a derivation change. 234
adds `policy_version` to the one-row `content_file_secret_lines_state` (an
ALTER alone). 235 replaces `eshu_secret_line_findings` and, in the same
message, moves that row to `not_built` with a new epoch only
`WHERE policy_version < 235`, so a re-apply changes nothing. Neither touches
`content_files`; the reducer's `lines.Repairer` rebuilds the side table outside
the migration, and reads use the legacy scan until it publishes.

The `migration-immutability` gate checks every added file
(`scripts/lib/migration_lock_shape.py`). It is a static check:

- Table-locking DDL: ALTER TABLE, ALTER INDEX, ALTER MATERIALIZED VIEW,
  CREATE INDEX or DROP INDEX without CONCURRENTLY, REINDEX or REFRESH
  MATERIALIZED VIEW without CONCURRENTLY, CREATE or DROP TRIGGER, CREATE or
  DROP RULE, DROP TABLE, CLUSTER, VACUUM FULL, TRUNCATE, and LOCK in any mode
  except ACCESS SHARE, ROW SHARE, or ROW EXCLUSIVE (those block neither
  readers nor writers). LOCK IN SHARE UPDATE EXCLUSIVE MODE is refused too: it
  blocks VACUUM, ANALYZE, and index builds for the whole backfill.
- Bulk DML: UPDATE, DELETE, MERGE, INSERT ... SELECT, a data-modifying CTE.
- It reads top-level statements, DO blocks (every IF, ELSIF, CASE, LOOP, and
  EXCEPTION branch), and same-file functions that an executed statement
  calls. An EXECUTE counts as DDL or DML when single-quoted or dollar-quoted
  text in its body names one. This is conservative: a RAISE message that
  names UPDATE beside an EXECUTE of DDL is refused too.
- Only a plain `CREATE TABLE` in the same file exempts DDL on that table.
  `CREATE TABLE IF NOT EXISTS` does not, because the table may already exist.
- It ignores statement order: DDL after the last DML is refused too.
- It does not see: trigger functions that the file's DML fires, functions
  from other migrations, single-quoted SQL function bodies, EXECUTE text that
  no literal contains, or a foreign key on an exempt new table, which locks
  the referenced table (SHARE ROW EXCLUSIVE).

There is no allowlist. 16 of the 188 shipped files have the refused shape.
They are immutable and are never re-checked.

## Migration 169 deployment note (#7961)

Do not edit 169, including its header. The file is immutable and #7946 pins
its checksum. The header says the backfill "takes row locks only" and is
"online-safe". Read it with these facts:

- Images with #7946 (main from merge 1ac63e871a): the tracked migrator runs
  169 in three committed phases on the advisory-lock connection.
  1. `add_column`: ACCESS EXCLUSIVE on `content_files`, catalog-only, held
     for under 1 ms. The lock request waits at most the 5 s `lock_timeout`
     per attempt, inside the 3-minute retry budget. While it waits, new
     readers queue behind it, so a long transaction on `content_files` at
     that moment can delay reads by up to 5 s per attempt. An autovacuum
     worker on `content_files` also holds a conflicting lock. An ordinary
     autovacuum yields only after `deadlock_timeout` (1 s by default). An
     anti-wraparound autovacuum does not yield, so the ALTER then waits for the
     full `lock_timeout` and retries. A heap-scaled run saw that
     case: add_column took 1,002 ms and a read waited 907 ms.
  2. `backfill`: the UPDATE holds ROW EXCLUSIVE and row locks only. Reads
     proceed.
  3. `analyze`: SHARE UPDATE EXCLUSIVE, which blocks neither reads nor
     writes.
- Images without #7946 (794b56a3fb and earlier): the migrator sends the file
  as one message. ACCESS EXCLUSIVE is then held through the whole backfill.
  On the #7961 fixture (157,422 rows, production index set), a read was
  blocked for 96.3 s. Do not roll such an image to an environment that has
  not applied 169.
- Any other tool that sends the whole file as one simple query has the same
  effect. Apply 169 only through the Eshu migrator.

On the production index set, the backfill costs about 0.65 to 0.89 ms and
58 KB of WAL per row. The figures and the live proof
(`../migration_169_reader_bound_live_test.go`) are in
(#7760).

## Migrations 188 to 190 deployment note (#7420)

188, 189 and 190 drop the per-fact foreign key
`fact_id REFERENCES fact_records(fact_id) ON DELETE CASCADE` from
`relationship_reference_candidate_keys`, `package_manifest_consumption_keys`
and `package_registry_identity_keys`. Read these facts before rollout:

- Deploy the #7420 PR1 image first (explicit key deletes at both retention
  fact delete sites, migrations 182 and 183). After the drop, those deletes
  are the only thing that removes key rows with their facts. The census
  `factkeys.OrphanCensusSQL` reads zero while they hold. If one release
  carries both PRs, a reducer from the older image that still runs retention
  after `db-migrate` leaves the key rows of the generations it prunes: run
  the census after the rollout and clear what it reports with
  `factkeys.OrphanCleanupSQL` (both quoted in the 3 AM runbook).
- Locks, measured on PostgreSQL 18.6: `DROP CONSTRAINT` takes ACCESS
  EXCLUSIVE on the key table and on `fact_records`. It is catalog-only (3.4 to
  17.6 ms on a 3M-fact fixture). A plain `ALTER TABLE ... DROP CONSTRAINT`
  locks the key table first, then waits for `fact_records` while it holds
  that lock. Ingestion writes a fact, then its keys, so the plain form
  deadlocks it (SQLSTATE 40P01). The migrator does not retry 40P01. Each file
  is therefore one `DO` block: it takes `LOCK TABLE fact_records IN ACCESS
  EXCLUSIVE MODE` (it waits while it holds nothing, bounded by the 5 s
  `lock_timeout`), then `LOCK TABLE <key table> IN ACCESS EXCLUSIVE MODE
  NOWAIT`, then the drop. It never waits while it holds a lock, so it cannot
  deadlock. If the key table is busy, the block fails at once with 55P03.
- While the block waits for `fact_records`, new readers and writers of
  `fact_records` queue behind it for up to 5 s per attempt, as with 169's
  `add_column` phase. Roll out when no long transaction holds `fact_records`.
- Each 55P03 is retried with backoff within the 3-minute lock retry budget
  (`schema_bootstrap_lock.go`). Each attempt logs a WARN `postgres schema
  migration waiting for a lock held by another session`
  (`event_name=bootstrap.postgres.migration.lock_wait`). If the budget runs
  out, `db-migrate` fails with
  `apply <name>: lock retry budget 3m0s for this bootstrap run exhausted after
  N attempts on <path> (...): ERROR: could not obtain lock on relation
  "<key table>" (SQLSTATE 55P03)`. It records nothing in the ledger and keeps
  the foreign key, so the next run retries; nothing is skipped
  (`TestFactKeyForeignKeyDropFailsLoudlyWhenKeyTableStaysBusyLive`).
- The local supervisor re-applies every definition at each start. The block
  finds no foreign key in `pg_constraint` and takes no table lock
  (`TestFactKeyForeignKeyDropMigrationsAreDeadlockFreeLive`). A plain
  `DROP CONSTRAINT IF EXISTS` would still take ACCESS EXCLUSIVE on the key
  table at every start.
- `migration_lock_shape.py check` classes `LOCK` as table-locking DDL. The
  files hold no DML, so each exits 0.
- Rollback: after the drop, a code-only rollback is safe only to the PR1
  image, which deletes the key rows explicitly. An image older than PR1
  relies on the cascade and would leave orphan key rows after each prune.
  Before rolling back that far, put the keys back with
  `go/internal/storage/postgres/testdata/7420-drop-key-sidecar-fks-reverse.sql` in psql.
  It starts with `SET lock_timeout = '5s';`: psql sets none, and without it
  a waiting lock request stalls every new writer of `fact_records` behind it
  until it is granted. Then census at zero, then `ADD ... NOT VALID` (SHARE
  ROW EXCLUSIVE on both tables, same lock order; held for the catalog change
  once granted, rerun the block on 55P03), then `VALIDATE CONSTRAINT` (SHARE
  UPDATE EXCLUSIVE on the key table, ROW SHARE on `fact_records`; one
  anti-join scan, 1.1 s for 3M key rows on the fixture, so size it from the
  table). Do not run the reverse procedure while an image with 188 to 190 can
  start the local supervisor, which drops the keys again. To roll forward
  later, run its step 4 (it deletes the 188 to 190 rows from
  `eshu_schema_migrations`) first: the tracked migrator skips recorded
  migrations, so without it the keys silently stay.

Evidence: (#7420).

## Migration 191 deployment note (#7427)

191 drops the `generation_id` foreign key of `eshu_search_index_terms` to
`scope_generations` (the parent and its 64 leaves). Read these facts before
rollout:

- Deploy dependency: the image that carries 191 must also carry #7427 PR1
  and PR2 (the pre-delete, the fail-closed freshness check, the census and
  the sweep). After the drop, retention's search index pre-delete (drained generations only) and the
  orphan census and sweep are what remove terms rows; readers join the active
  generation, so orphans are never read.
- No quiesce step: retention and the search writers keep running (arbiter
  ruling). The block is deadlock-free against them; each attempt waits at
  most the 5 s `lock_timeout` or fails with 55P03, which the migrator
  retries. Quieting writers is only a contingency for repeated 55P03 beyond
  the retry budget.
- Autovacuum on any terms leaf is a 55P03 cause that does not go away by
  itself: the `NOWAIT` request never waits, so it never makes autovacuum
  cancel itself, and every retry inside that vacuum fails at once, naming the
  leaf. Find it as `backend_type = 'autovacuum worker'` in `pg_stat_activity`
  with `eshu_search_index_terms_pNN` in its query. Cancel a regular worker with
  `pg_cancel_backend(pid)` and rerun db-migrate; leave an anti-wraparound
  vacuum (`(to prevent wraparound)`) to finish. The roughly 0.4^12 all-fail
  estimate in the evidence note holds only for uncorrelated holders.
- After the deploy, run
  (#7427)
  (no terms key in `pg_constraint`, the 191 ledger row, the orphan census)
  and read `eshu_dp_search_index_orphan_generations{table}`.
- Locks, measured on PostgreSQL 18.6: ACCESS EXCLUSIVE on the terms parent,
  its 64 leaves and `scope_generations`, catalog-only, held 8-16 ms (8.2-9.7 ms
  from the `scope_generations` grant to commit end; 10.6-15.6 ms timed from
  before the catalog lookup). A plain
  `ALTER TABLE ... DROP CONSTRAINT` locks the terms tables first and then
  waits for `scope_generations`; retention takes the reverse order, so the
  plain form deadlocks it (SQLSTATE 40P01, not retried). The file is one `DO`
  block: it finds the key in `pg_constraint` (either name:
  `eshu_search_index_terms_generation_id_fkey` or, after the 039a cutover,
  `eshu_search_index_terms_shadow_generation_id_fkey`), waits for
  `scope_generations` while it holds nothing (bounded by the 5 s
  `lock_timeout`), then takes the terms parent with `NOWAIT`. A terms
  statement in flight makes it fail at once with 55P03, which the migrator
  retries within its 3-minute budget. While it waits, new users of
  `scope_generations` queue behind it for up to 5 s per attempt.
- A re-run finds no key and takes no table lock.
- Rollback: a code-only rollback is safe to the PR2 image. An image older
  than PR1 relies on the cascade; run
  (#7427) first
  (NOT VALID, then VALIDATE, with `SET lock_timeout`). Its last step deletes
  the 191 ledger row so a later roll-forward drops the key again.

Evidence: (#7427).

## Migrations 212 to 216: supply-chain runtime fallback indexes (#8835)

These five immutable files add separate partial indexes for padded workload,
service, and environment values. The first four index the exact `BTRIM` scalar
expression. Migration 212 indexes the `fact_id` of workload-identity rows whose
entity keys contain padded strings; the reader still checks the complete
normalized entity value. Its work grows with the number of padded identity rows.
The 100,000-padded-row fixture returned the selective hit and miss in 215.121
and 207.802 ms, within the existing 500 ms plan bound, while reading all
100,002 qualifying index entries. This is fixture evidence, not a bound for a
larger production population.

Each file contains one `CREATE INDEX CONCURRENTLY` so ordinary fact writers can
continue during an upgrade. The tracked bootstrap path checks for invalid
concurrent indexes, drops them, and retries the build; `IF NOT EXISTS` alone
would retain an invalid index. Preserve the raw-value indexes from migrations
079 and 080. An application-code rollback leaves the additive indexes in place
and the old raw predicates usable. If an operator deliberately drops one of
these new indexes on a disposable rollback, its recorded migration must also
be removed before the tracked migrator can recreate it.

## Migrations 217 to 229: supply-chain impact active-evidence anchors (#8880)

These thirteen files are generated from `storage/postgres/facts/impact`
(`TestNewIndexStatementsMatchMigrations`), one `CREATE INDEX CONCURRENTLY` each,
all on `fact_records`. They run one after another, and each build scans the
table twice; 228 and 229 also read every file fact's payload. On the local
fixture each built in about 2 seconds at 16 KB to 2.5 MB; hosted build time
and size are not measured.

Before the schema Job runs, pause `supply_chain_impact` claims (an
`ESHU_REDUCER_CLAIM_DOMAINS` allowlist that leaves the domain out) and wait for
claimed items to finish. A concurrent build waits for every transaction holding
an older snapshot, and the pre-#8880 loader holds one repeatable-read
transaction per load call, across all of that call's pages: on one hosted
deployment a single call held its transaction open for about 83 minutes. Raise the schema Job's deadline above the chart's 600 s
default for this rollout. If the new code starts before an index is valid it
returns the same rows, only slower; a missing 229 costs the most. Steps and
progress signals: (#8880)
(Deployment).

## Migration 233: security-alert latest work item index (#8840)

This file adds `workflow_work_items_security_alert_scope_updated_idx` on
`(scope_id, updated_at DESC, work_item_id ASC) WHERE collector_kind =
'security_alert'` as the only statement, built `CONCURRENTLY`, so claims and
completions keep writing during the upgrade. The security-alert
collection-state read uses it to find each target's newest work item with a
one-entry probe. It replaces a scan and sort of the target's whole history.

The index is partial on purpose. A full `(collector_kind, scope_id,
updated_at DESC)` key also took over the work-item retention prune's
newer-row probe, which then walked every newer row whose status differed
(8x to 13x slower on a recovered-target seed). The prune matches
`collector_kind` against the outer row, so the planner cannot use the partial
index there, and the prune keeps its plan. Only `security_alert` work items
pay the extra B-tree entry. If the index is missing or invalid, the read
returns the same rows, only slower, and past its 1 s deadline it fails
closed. Main has since taken 230-232, so this branch takes 233. Evidence:
(#8840).

## Migrations 245 and 246: reopen-aware shared-intent age (#9320)

245 adds the nullable `shared_projection_intents.reopened_at` (catalog-only;
see above). The admin `repo_dependency` reopen and the rebuild reset stamp it,
and the status `shared_projection_pending` aggregate reads
`MIN(COALESCE(reopened_at, created_at))`. `created_at` stays the acceptance
epoch and pending order key (#7323). A fresh insert leaves `reopened_at` NULL
and the upsert never clears `completed_at`, so the COALESCE is the reopen time
only for a reopened intent.

246 adds `shared_projection_intents_domain_pending_age_idx` on
`(projection_domain, created_at) INCLUDE (reopened_at) WHERE completed_at IS
NULL`, the only statement, built `CONCURRENTLY` (the 108 pattern: no bootstrap
constant). It must follow 245 because it includes the column. It is partial so
a completion or a completed-row re-upsert adds no entry. It does not replace
`shared_projection_intents_pending_idx`, which is not partial and serves the
liveness `completed_at > $5` probe. Status readiness waits for the latest
migration receipt, so it reports not ready until 246's build finishes.

## Migration 271: owned-target slot progress (#9776)

`271_owned_target_slot_progress.sql` creates `owned_target_slot_progress`: one row
per (collector instance, derivation kind, virtual slot), at most 1,024 per
instance whatever the target total. It is DDL only on a new empty table, so it
takes no lock on an existing relation, and `REVOKE ALL ... FROM PUBLIC` keeps it
with the owning role. A missing row orders as the oldest slot, so a
deleted row costs one repeat window, never a missed target. Numbered 271
because 270 was held by an unmerged migration; re-derive the digest, the count
and the manifest row in `embed_invariant_test.go` and
`migration_checksum_manifest_test.go` if the number moves on rebase.

## Migration 280: Crossplane XRD entity index (#10005)

`280_fact_records_crossplane_xrd_entity_idx.sql` adds
`fact_records_crossplane_xrd_entity_idx` on `(scope_id, generation_id,
observed_at, fact_id)` over git XRD content entities. It is the only
statement, built `CONCURRENTLY` like 273 and 276. The Crossplane XRD read and
its derived delta-base read join on the key prefix and page in its order. The
predicate is their filter modulo the alias, and
`TestCrossplaneXRDIndexPredicateMatchesTheReader` pins it to the reader and
to the Go DDL (`schema_fact_records_crossplane.go`).
`TestCrossplaneXRDReadsUseThePartialIndexLive` pins the plan of both texts.

The build holds SHARE UPDATE EXCLUSIVE on `fact_records`. Writers continue,
and VACUUM, ANALYZE, and other DDL on the table wait for the build. It also
waits for every transaction older than its snapshot. On the 297 MB-heap shim
it took 1.0 s while three inserts committed. Dropping the index (`DROP INDEX
CONCURRENTLY`) is safe: it is not a constraint, so the reads return the same
rows, only slower. Its recorded migration must then be removed before the
tracked migrator rebuilds it. Numbered 280: 279 went to main's #9975
autovacuum file on rebase, so this lane takes the next free slot;
re-derive the digest, the count, and the manifest row if the number moves
again. Evidence: (#10005).

## Migration 283: vulnerability CVE key expression statistics (#10050)

`283_fact_records_vulnerability_cve_id_stats.sql` adds the
`fact_records_vulnerability_cve_id_stats` extended-statistics object on
`((payload->>'cve_id'))` from `fact_records`, then `ANALYZE fact_records`,
following migration 119's pattern. PostgreSQL ignores a partial index's
expression statistics for selectivity, so the CVE key probes
(`vulnerability_cve_id`, `vulnerability_upstream_cve_id`, and the sibling
`security_alert_cve_id`) priced every id at the default 1/200 and the
custom plan walked the whole advisory index at 172 to 199 ids and from
389 (#9994 chunked one statement at 120 ids around this). With the object
the estimate is monotonic (no fall at 200 ids) and both CVE-index probes
hold their anchor at every length 1..400 plus 1000/2000, custom and
generic, at page costs 1.1 and 4.

Deliberately single-expression: a multivariate object on `(fact_kind,
cve_id)` bought nothing locally (the combos are too rare in an ANALYZE
sample to populate the MCV list). The estimate stays ~10x under actual
from the kind x expression product, so the claim is plan stability only
and `MaxCVEIDsPerStatement` (120) stays until QA-scale plans re-derive
it. `TestCVEIDExpressionStatisticsMigrationExists` pins the file's shape;
`TestSupplyChainImpactCVEStatsHoldProbePastTheWalkLive` pins the plans
with a DROP-object control, and
`TestSupplyChainImpactSecurityAlertCVEProbeBeforeAfterStatsLive` pins the
sibling probe. Evidence: (#10050).

## Migrations 367 and 368: collector_instances projection

Lock level, grants, rollout order, and rollback for the typed
`collector_instances` projection (367) and the in-place
`reconcile_public_advisories_v1` replacement that projects
public-advisory-owned rows (368, apply before the new coordinator binary):
[`collector-instance-projection.md`](collector-instance-projection.md).

## Migration 372: completion guard WHEN clause

`372_scanner_public_advisory_completion_guard_when.sql` replaces only the 260 trigger, adding `WHEN ((NEW.status <> 'completed' OR OLD.status = 'completed' OR OLD.collector_kind <> 'vulnerability_intelligence') IS NOT TRUE)`. Those are the guard function's own column tests, so non-completion or retire updates never enter the SECURITY INVOKER body or read `scanner_advisory_public_registrations`. The body is unchanged, taking SHARE ROW EXCLUSIVE on `workflow_work_items` only for catalog writes. Re-applying 260 restores the stricter unscoped trigger before 372 scopes it again; rollback runs 260's trigger statement and deletes the 372 ledger row. `TestPublicAdvisoryCompletionGuardWhenComplementsTheGuardColumnTests` derives the clause from 260; the `TestPublicAdvisoryCompletionGuard*Live` proofs pin it.

## AWS cross-scope, ECS state, cloud owner search, DNS read-model, winners, and deployment config migrations

Migration `453_content_entities_config_kind_partial_idx.sql` (#12308) adds concurrent partial B-tree `content_entities_config_kind_partial_idx` (`repo_id`, `relative_path`, `start_line`, `entity_id`, `(metadata->>'config_kind')`) for `Variable` deployment-config rows.

Migrations `454_eshu_tfstate_resource_anchor_keys_v1.sql`, `455_fact_records_tfstate_resource_anchor_keys_v1_idx.sql`, `456_fact_records_terraform_state_managed_type_idx.sql`, and `457_fact_records_tfstate_tag_observation_keyset_idx.sql` (`#12307`) add the immutable tfstate anchor/ID extractor `eshu_tfstate_resource_anchor_keys_v1(jsonb)`, its concurrent partial GIN index `fact_records_tfstate_resource_anchor_keys_v1_idx`, the concurrent partial managed-type index `fact_records_terraform_state_managed_type_idx`, and the concurrent partial tag-observation keyset index `fact_records_tfstate_tag_observation_keyset_idx` (`(scope_id, generation_id, fact_id)` where `fact_kind = 'terraform_state_tag_observation' AND is_tombstone = FALSE`) backing `CrossStackStore`.

Migrations `458_fact_records_aws_ssm_host_app_name_lookup_idx.sql` and `459_fact_records_aws_ssm_host_instance_lookup_idx.sql` (`#12310`) add concurrent partial B-tree indexes on `fact_records` for active SSM host application name/prefix (`text_pattern_ops`) and `instance_id` lookups (`../facts/ssmhost/README.md`). Migration `460_dns_records_current_scope_keyset_idx.sql` (`#12222`, `PRRT_kwDOSU-uHM7AximS`) adds `dns_records_current_scope_keyset_idx` (`CONCURRENTLY`) on `dns_records_current (scope_id, normalized_record_name, record_type, hosted_zone_id, record_uid)` so scope-bounded DNS reads stay inside granted scopes in keyset order without a `BitmapAnd` scan of `dns_records_current_keyset_idx` or an in-memory `Sort`. Migration `461_fact_records_ssm_host_instance_idx.sql` (`#12310` round 2) adds concurrent partial expression index `fact_records_ssm_host_instance_idx` on `fact_records` serving the cross-scope SSM host instance read (`ListSSMHostFactEnvelopes`); it complements kind-leading `459` for `instance_id`-first predicates.

Migration `462_dns_records_current_cloudflare_provider.sql` (#12303) widens the `dns_records_current.provider` check constraint to permit `'cloudflare'` using `ADD CONSTRAINT ... NOT VALID` followed by `VALIDATE CONSTRAINT`. Migrations `463_fact_work_items_cross_scope_source_v4_idx.sql`, `464_drop_fact_work_items_cross_scope_source_v3_idx.sql`, and `465_cloudflare_cross_scope_completion_producers.sql` (#12303) widen the cross-scope completion consumer lookup index to `cloudflare_resource_materialization`, drop `v3` concurrently, and admit `gcp_resource_materialization` and `cloudflare_resource_materialization` to `cross_scope_completion_events` (`ADD CONSTRAINT ... NOT VALID` + `VALIDATE CONSTRAINT`) and the fallback trigger.

Migration `466_kubernetes_live_objects_current.sql` (#12230) creates `kubernetes_live_objects_current`, the current-state read model for live Kubernetes objects keyed by `(cluster_id, object_id)` with `scope_id` referencing `ingestion_scopes ON DELETE CASCADE` (retirement census disposition phase 3). It adds B-tree browse, scope/prune, and kind/name indexes, partial indexes on `service_account`, `node_name`, `owning_repo_id`, `workload_id`, and `argocd_app`, and GIN indexes on `labels` (`jsonb_path_ops`), `image_refs`, `hostnames`, and `lb_hostnames`. No column holds Secret or ConfigMap values or annotations (`../kubernetes/README.md`).

Migrations `467_graph_node_owner_cloud_resource_raw_identity_idx.sql`, `468_fact_records_cloud_resource_identity_origin_raw_idx.sql`, `469_fact_records_cloud_resource_identity_raw_idx.sql`, and `470_graph_node_owner_cloud_resource_managed_origin_idx.sql` (#12419) add four concurrent partial expression indexes supporting set-based cloud resource summary, `management_origin` filtering, `owning_repo_id` bridging, and keyspace bridging (`payloadcore.CloudResourceUID` in `graph_node_owner` vs `cloudinventory.ResolveProviderIdentity` in `reducer_cloud_resource_identity`) with Azure `/subscriptions/...` case-folding: `467` indexes normalized owner raw identity (`arn` / `resource_id`), `468` sparsely indexes `(management_origin, raw_identity)` for managed (`'applied'`, `'declared'`) identity rows only, `469` indexes normalized `raw_identity` for enrichment and observed-origin probes, and `470` sparsely indexes `(management_origin, uid)` on `graph_node_owner` for `'applied'` / `'declared'` rows.

Migration `471_kubernetes_live_objects_current_read_idx.sql` (#12232) adds the fleet Kubernetes resource read indexes on `kubernetes_live_objects_current`: partial B-tree `kubernetes_live_objects_current_environment_browse_idx` (`environment`, then the browse keyset order) `WHERE environment <> ''`, partial B-tree `kubernetes_live_objects_current_node_instance_type_idx` `WHERE node_instance_type <> ''`, B-tree `kubernetes_live_objects_current_cluster_observed_idx` (`cluster_id`, `observed_at DESC`) for per-cluster freshness, B-tree `kubernetes_live_objects_current_object_idx` (`object_id`) for the topology anchor read without `cluster_id`, and GIN `kubernetes_live_objects_current_name_trgm_idx` (`name gin_trgm_ops`) for the `q` substring search. The file holds several statements, so it builds without `CONCURRENTLY`; 466 is in the same unreleased series, so the table is empty or holds one fresh projection on every upgrade path.

Migration `472_content_file_secret_lines_arn_exclusion.sql` (#12420) replaces `eshu_secret_line_findings(file_content TEXT)` to neutralize AWS Secrets Manager and KMS resource ARN references (`detect.AWSARNReferencePattern`) before matching `SQLPattern` and running the classification CASE, and bumps `content_file_secret_lines_state` to `policy_version = 472` / `state = 'not_built'` / `epoch = epoch + 1` where `policy_version < 472` so the reducer repair rebuilds cleanly.

Migration `473_repository_content_coverage_summaries.sql` (#12420) creates `repository_content_coverage_summaries`, a per-repository pre-computed content coverage rollup table keyed by `repo_id` (retirement census disposition step 2e), without a blocking backfill inside the migration transaction. `ContentWriter.Write` refreshes the row on content writes, and `ContentReader.RepositoryCoverage` reads it first in O(1) with a collapsed live-aggregate fallback.

Migration `474_observability_pagerduty_read_models.sql` (#12235) adds `observability_assets_current`, `pagerduty_entities_current`, and `incidents_current` (`scope_id` FK `ON DELETE CASCADE`, retirement phase 3) with fleet search, keyset cursor, GIN, and trigram indexes (`../observabilityassets/README.md`, `../pagerdutyentities/README.md`). Migrations `480_incidents_current_fleet_created_browse_idx.sql` and `481_incidents_current_provider_status_created_idx.sql` (#12237) concurrently add `incidents_current_fleet_created_browse_idx` and `incidents_current_provider_status_created_idx` on `incidents_current` so unfiltered, deep-cursor, and `(provider, status)` pages of `GET /api/v0/incidents` walk an index in keyset order without a `Seq Scan` or blocking `SHARE` lock.

Migration `475_backfill_repository_content_coverage_summaries.sql` (#12415) idempotently backfills `repository_content_coverage_summaries` from pre-existing `content_files` and `content_entities` via `FULL OUTER JOIN` and `ON CONFLICT (repo_id) DO NOTHING`, matching the exact JSON shapes and ordering expected by `ContentReader.RepositoryCoverage` and `ContentWriter.Write`.

Migrations `476_fact_records_runtime_context_exception_idx.sql` and `477_fact_records_vulnerability_epss_active_scan_idx.sql` (#12445) add two concurrent partial indexes on `fact_records` for the supply-chain impact reads. `476` holds only the runtime-context facts (`reducer_workload_identity`, `reducer_service_catalog_correlation`, `reducer_platform_materialization`, `reducer_ci_cd_run_correlation`) whose decoded repository is not pinned to their own envelope scope; its predicate is rendered by `supplyChainRuntimeContextExceptionPredicate` in `go/internal/query/supply/chain/impact`, and `TestRuntimeContextExceptionMigrationMatchesPredicate` pins these bytes to it so the planner proves the index from the query arm. `477` is the active `vulnerability.epss_score` `(scope_id, generation_id, fact_id)` scan anchor, the EPSS twin of `fact_records_vulnerability_known_exploited_active_scan_idx`, serving the readiness exploitability family's unanchored arm. Migrations `478_container_image_identity_current_supports_legacy_materialized.sql` and `479_supply_chain_impact_winners_rollup_cover_idx.sql` (#12415) optimize posture aggregate reads: `478` replaces `container_image_identity_current_supports` (`WITH (security_invoker = true)`) identically to `092a` while materializing `legacy_facts` inside the second `UNION ALL` arm so PostgreSQL drives from `fact_records` partial indexes without breaking outer predicate pushdown into arm 1, and `479` adds the concurrent covering partial index `supply_chain_impact_winners_rollup_cover_idx` on `supply_chain_impact_canonical_winners (impact_status, severity_bucket, priority_bucket) INCLUDE (repository_id, package_id, suppression_state, suppression_expires_at, winner_fact_id) WHERE winner_scope_id NOT LIKE 'image://derived/%'` for `AggregateWinnersUnscopedCombinedCountQuery`. Migration `482_cloud_vulnerability_posture_read_models.sql` (#12454) adds `cloud_vulnerability_posture_current`, `cloud_vulnerability_snapshots`, `cloud_vulnerability_findings`, `cloud_trusted_advisor_checks_current`, `cloud_trusted_advisor_resources_current`, and `cloud_account_metadata_current` (`scope_id` FK `ON DELETE CASCADE`, retirement phase 3; `../cloudposture/README.md`).

Migrations `483_fact_work_items_cross_scope_source_v5_idx.sql` and `484_drop_fact_work_items_cross_scope_source_v4_idx.sql` (#12462) widen the cross-scope completion consumer lookup index to include `cloud_resource_ownership_correlation` and drop `v4` concurrently. Migrations `492`–`494` (#12489) add the cloud resource list enrichment drift-key indexes and key statistics; see [`cloud-resource-list-enrichment.md`](cloud-resource-list-enrichment.md). Migration `497_supply_chain_read_models.sql` (#12257) adds `sbom_components_current`, `security_scanning_alerts_current`, `cicd_runs_current`, and `cicd_deployments_current`, and `498_supply_chain_read_models_browse_indexes.sql` (#12259) adds browse keyset indexes on the scanning-alert and CI/CD tables. Migration `499_identity_provider_configs_branding.sql` (#12774) adds nullable `display_label` (1-64 characters) and `brand_preset` (`github`, `okta`, `oidc`, `saml`) columns to `identity_provider_configs` for operator-branded pre-auth sign-in labels; both are additive and NULL means the generic label. Migrations `500_identity_bootstrap_setup_completed_at.sql` and `500b_identity_bootstrap_setup_completed_at_backfill.sql` (#12776) add `setup_completed_at` to `identity_bootstrap_credentials` and idempotently backfill pre-existing consumed rows (split per #7961). Migration `501_goal5_work_items_and_vault_inventory_current.sql` (#12262) adds `work_items_current` (Jira issues keyed by `(scope_id, provider, provider_work_item_id)`, upsert plus fenced tombstone delete, never pruned because the collector is incremental) and `vault_inventory_current` (Vault mounts, roles, ACL policies, KV metadata, and identity objects keyed by `(scope_id, entity_kind, entity_key)`, pruned only on a generation with no coverage warning). Both use the #12769 generation-aware fence, and `vault_inventory_current` carries no secret value, token, lease, or credential column. Migration `502_goal5_gcp_iam_bindings_current.sql` (#12262) adds `gcp_iam_bindings_current` (one GCP IAM role binding per row, keyed by `(scope_id, binding_key)`, fenced upsert and tombstone delete, pruned only on a generation with no `gcp_collection_warning` and no quarantined fact); `members` keeps only class and fingerprint pairs and `member_principals` only non-personal principals. Migration `503_work_items_current_external_links_gin.sql` (#12263) adds a concurrent `jsonb_path_ops` GIN index on `work_items_current.external_links` so the Incident `TRACKED_BY` bridge reads the rows holding one incident URL fingerprint with a containment probe instead of a table scan. Migrations `504_work_items_current_updated_browse_idx.sql` and `505_work_items_current_components_gin_idx.sql` (#12264) concurrently add the `(updated_at DESC, work_item_key, scope_id, provider, provider_work_item_id)` browse keyset index and `components` GIN index on `work_items_current`. Migration `506_fact_records_domain_family_additive.sql` (#11944 Stage 2B PR1) installs the immutable fail-closed `fact_domain_family(TEXT)` helper mirroring `go/internal/facts/domain_family.go` (266 kinds across 8 families), adds nullable `fact_records.domain_family TEXT` (metadata-only), and attaches `fact_records_domain_family_matches_kind_chk` (`NOT VALID`) without any bulk `UPDATE`. Migration `507_incident_finding_keys.sql` (#12857) adds `incident_finding_keys` (`scope_id` FK `ON DELETE CASCADE`, retirement phase 3), keyed by `(finding_key, incident_uid)` with `incident_finding_keys_scope_generation_idx` on `(scope_id, generation_id)` so the incident-side caller replaces one scope's extracted finding keys under a per-scope advisory lock and active-generation fence while the finding-side caller probes candidate incidents by `finding_key` (`../incidentfinding/README.md`). Migration `508_fact_records_domain_family_backfill_markers.sql` (#11944 Stage 2B PR2b) creates `fact_records_domain_family_backfill_markers` and `fact_records_domain_family_backfill_progress` for the resumable DB-cursor online backfill without indexing `fact_records`. Migration `509_fact_domain_family_cloudtrail_activity_summary.sql` (#12858) replaces `fact_domain_family(TEXT)` (`CREATE OR REPLACE FUNCTION`, metadata-only) to map `aws_cloudtrail_activity_summary` to `cloud_infra` (59 `cloud_infra` kinds, 267 total across 8 families). Migration `510_fact_work_items_nvd_baseline_live_idx.sql` (#11941 Wave 16A PR3) concurrently adds the partial index `fact_work_items_nvd_baseline_live_idx` on `fact_work_items (scope_id COLLATE "C", generation_id)` where `stage = 'reducer' AND status IN ('pending', 'retrying', 'claimed', 'running') AND generation_id <> '' AND strpos(scope_id, 'vuln-intel://nvd/_baseline/') = 1` so `NVDBaselineUndrainedGenerationRowsSQL` (shared by `gate_waited_generations` in `claimReducerWorkBatchQuery` and `NVDBaselineUndrainedGenerationsQuery`) scans only live NVD baseline rows instead of every active reducer row. Migration `511_fact_records_domain_family_fact_id_uniq.sql` (#11944 Stage 2B PR3a) concurrently adds the composite unique index `fact_records_domain_family_fact_id_uniq` on `fact_records (domain_family, fact_id)` as a sole statement with standard `NULLS DISTINCT` (never blocks concurrent DML; `fact_records_pkey (fact_id)` is untouched), ahead of the PR4 composite primary key; the PR3b `ON CONFLICT (domain_family, fact_id)` writer cutover is strictly sequenced after all writers dual-write non-`NULL` `domain_family`, the backfill converges to `0` `NULL` rows, and subsequent `NOT NULL` migrations are validated. Migration `512_fact_records_domain_family_matches_kind_validate.sql` (#11944 Stage 2B PR3a) validates `fact_records_domain_family_matches_kind_chk` (`SHARE UPDATE EXCLUSIVE` only, never blocks concurrent DML; safe with residual `NULL` rows since the constraint permits `domain_family IS NULL`). Migration `513_fact_records_container_image_identity_row_guard.sql` (#11944 Stage 2B Pre-PR4) replaces 088's two transition-table statement triggers on `fact_records` with one partition-compatible `FOR EACH ROW WHEN` trigger (`fact_records_legacy_container_image_identity_cutover_guard_row`) carrying the exact 088 legacy-row predicate, and drops `guard_legacy_container_image_identity_statement()`; metadata-only, no table rewrite, no extra grants, and 088 itself untouched. Migration `514_drop_fact_records_domain_family_fact_id_uniq.sql` (#11944 Stage 2B P0 hotfix) drops 511's composite unique index `fact_records_domain_family_fact_id_uniq` as a sole-statement `DROP INDEX CONCURRENTLY IF EXISTS` (schema-unqualified, never blocks concurrent DML): PostgreSQL probes the `ON CONFLICT (fact_id)` arbiter with `UNIQUE_CHECK_PARTIAL` but every non-arbiter unique index with `UNIQUE_CHECK_YES`, so two coexisting unique indexes abort concurrent first-inserts of the same `fact_id` with `23505`, and the symmetric failure under `ON CONFLICT (domain_family, fact_id)` rules out keeping both; `PRIMARY KEY (domain_family, fact_id)` will be the sole PK on the PR4 partitioned shadow table instead. Migrations `515_fact_records_domain_family_not_null_not_valid.sql` and `516_fact_records_domain_family_not_null_validate.sql` (#11944 Stage 2B PR3) enforce `fact_records.domain_family NOT NULL` in two zero-lock files via PostgreSQL 18 named `NOT NULL` constraints: `515` runs a guarded idempotent `DO` block installing `fact_records_domain_family_not_null` as `NOT VALID` (metadata-only, zero full-table scan, brief catalog `ACCESS EXCLUSIVE` only; every new `NULL` `INSERT`/`UPDATE` fails closed with `SQLSTATE 23502`; pre-existing `NULL` rows stay readable and deletable but any `UPDATE` of them must assign a non-`NULL` `domain_family` because MVCC `UPDATE` re-checks `NOT VALID` `NOT NULL` constraints on every new tuple), and `516` runs a guarded fail-closed `DO` block executing `VALIDATE CONSTRAINT` in a separate committed transaction (`SHARE UPDATE EXCLUSIVE` only, never blocks concurrent reads/writes; aborts with `SQLSTATE 23502` leaving the constraint unvalidated if any `NULL` row remains, and is a zero-lock no-op once validated). Both guards skip cleanly on PR4's partitioned `fact_records` (`domain_family TEXT NOT NULL` at `CREATE` time sets `attnotnull`), and legacy 17-column `INSERT`s omitting `domain_family` now fail closed with `23502`. Migration `517_fact_records_partition_shadow.sql` (#11944 Stage 2B PR4a part 2) stages the online shadow `PARTITION BY LIST (domain_family)` parent with exactly the 8 fixed leaves (`code`, `documentation`, `cloud_infra`, `identity_secrets`, `kubernetes_runtime`, `supply_chain`, `operations`, `reducer_derived`; no `DEFAULT` partition) plus the `fact_records_partition_backfill_markers`, `fact_records_partition_backfill_progress`, and `fact_records_partition_delta` side tables and the `SECURITY DEFINER` delta-capture function. It is pure DDL in two guarded `DO` blocks (the lock-shape gate reads migration-time `EXECUTE` of DML text plus locking `CREATE TRIGGER` as lock-through-DML in one file, so the function ships here and the trigger in `517b`, the way `516` split from `515`): when `current_schema() = 'public'` the shadow lives in `eshu_partition_stage` under canonical final names (`fact_records` / `fact_records_<family>`) so `518`'s `SET SCHEMA public` needs zero index renames, otherwise beside live `fact_records` as `fact_records_partition_shadow` (+ `fact_records_partition_shadow_<family>` leaves) for roles without `CREATE SCHEMA`. The shadow carries the exact 18 live columns with sole `PRIMARY KEY (domain_family, fact_id)` (the only unique index: the #12897 dual-unique hazard cannot recur), the strict `fact_records_domain_family_matches_kind_chk`, and 279's autovacuum reloptions on every leaf (PG18 forbids them on `relkind = 'p'` parents); outbound FKs, secondary indexes, and the 8 production row triggers stay out (the Go Phase 2 builds FKs/indexes after the copy, `518` attaches triggers at cutover). Every `DO` block returns at once when live `fact_records` already has `relkind = 'p'`, so re-apply after `518` is a clean no-op; the capture function has the delta-table schema bound statically at migration time (`EXECUTE format ... current_schema()`, zero runtime dynamic SQL) with `SET search_path = ''` and `REVOKE ALL ON FUNCTION ... FROM PUBLIC`, so least-privilege writers never hit `42501` while no unprivileged role can attach the function to its own table (Wave 25B P0 #1). Migration `517b_fact_records_partition_delta_trigger.sql` attaches the guarded `CREATE TRIGGER` firing that function (pre-cutover re-apply probes `pg_trigger` first and takes zero lock; Wave 25B P2 #12). `fact_records_partition_shadow_test.go` pins the shape (8 exact leaves, no `DEFAULT`, `SECURITY DEFINER`, 16 leaf reloptions, `REVOKE ALL ON FUNCTION ... FROM PUBLIC`, zero `TG_TABLE_SCHEMA`, zero literal `CREATE INDEX`, zero statement-level DML). Migrations `519_collector_evidence_summary_materialization.sql`, `520_collector_evidence_summary_fillfactor.sql`, and `521_drop_collector_evidence_summary_scope_gen_idx.sql` (leaving `518` reserved for `#11944` Stage 2B PR4 cutover) stop `collector_evidence_summary` bloat: `519` adds the 1-row `collector_evidence_summary_materialization` watermark table (`fillfactor = 50`) so `rebuildCollectorEvidenceSummarySQL` uses write-on-change (`WHERE ... IS DISTINCT FROM ...`) and `LastCollectorEvidenceMaterializedAt` stays O(1) via short-circuited `COALESCE`; `520` sets `collector_evidence_summary` `fillfactor = 70` (catalog-only `SHARE UPDATE EXCLUSIVE`); and `521` concurrently drops the redundant prefix index `collector_evidence_summary_scope_gen_idx` (a strict leading prefix of `collector_evidence_summary_pkey`). Migration `522_shared_projection_intents_acceptance_stats.sql` (#12926) adds the dependencies-only extended-statistics object `shared_projection_intents_acceptance_domain_stats` on `shared_projection_intents (scope_id, acceptance_unit_id, source_run_id, generation_id, projection_domain)` and `ANALYZE`s the table (`SHARE UPDATE EXCLUSIVE` only, never blocks reads or writes; no index): without it the planner multiplies the run-key selectivities to `rows=1` per run, and the code-reachability loader's per-domain backward index-tip probe on `shared_projection_intents_acceptance_completed_idx` ties with the `acceptance_lookup_idx` heap walk the QA environment chose. Migration `523_collector_evidence_summary_full_materialization.sql` (#12925) adds the 1-row `collector_evidence_summary_full_materialization` full-resweep watermark (`fillfactor = 50`): only `RebuildAllCollectorEvidence` writes it, so the reducer maintainer runs the incremental `RefreshChangedCollectorEvidence` every cadence and the full resweep as a 30-minute backstop. It is a new table rather than `ALTER TABLE ... ADD COLUMN` on `collector_evidence_summary_materialization` because every running full resweep holds `ROW EXCLUSIVE` on that table for its whole statement, which would hold the `ACCESS EXCLUSIVE` `ADD COLUMN` past the schema lock timeout. Migration `523b_fact_records_stop_write_triggers_allow_domain_family_backfill.sql` (#12940) replaces the five `fact_records` row trigger functions that refuse or dirty-mark the online `domain_family` backfill: the stop-write functions `reject_supply_chain_impact_finding_fact_record_write()` (358), `reject_container_image_identity_fact_record_write()` (092), and `guard_legacy_container_image_identity_row()` (513), and the AFTER dirty marks `supply_chain_impact_finding_supports_mark_dirty()` (338) and `package_manifest_consumption_keys_mark_dirty()` (139, triggers from 143). Each keeps its shipped body and attributes behind one leading guard that returns at once (`NEW` from the stop-write functions, `NULL` from the marks) only for an `UPDATE` setting `domain_family` from `NULL` to non-`NULL` while all 17 other columns stay `IS NOT DISTINCT FROM` `OLD`; 338's function is re-hardened in 338's own order (`SECURITY DEFINER`, `ALTER FUNCTION ... SET search_path FROM CURRENT` to `pg_catalog`, this schema, `pg_temp`, `REVOKE ALL ... FROM PUBLIC`). There is no trigger DDL, no `ALTER TABLE`, and no lock on `fact_records`. Every `INSERT`, `DELETE`, and other `UPDATE` still raises or marks as shipped, the 513 guard runs before its isolation check and advisory lock, 517b's delta capture is untouched, and the guard can never pass after `524` (`domain_family` is the `NOT NULL` partition key). It sorts between `523` and `524` and is never deferred, so a mid-backfill database applies it in the same bootstrap run whose `524` refuses; `/readyz` still keys on `524`. `fact_records_stop_write_triggers_backfill_test.go` pins the shape and `../fact_records_stop_write_backfill_live_test.go` proves it on PostgreSQL 18. Migration `524_fact_records_partition_cutover.sql` (#11944 Stage 2B PR4b) is the atomic PARTITION BY LIST (domain_family) cutover promoting the 517 shadow to live fact_records in one guarded idempotent DO block (pure DDL, no-op once relkind is p, 5s lock timeout): populated DBs fail closed unless the ready marker exists, the delta log is empty, both outbound FKs are validated, and every live secondary index has its planned shadow build (verified pre-lock, delta re-probed post-lock), while fresh DBs clone all live secondary indexes from pg_get_indexdef with the exact partitionbackfill routing/naming/reloptions/63-byte rules plus both FKs validated; the shared swap captures grants via aclexplode, the 8 row triggers, the 6 extended statistics, the exact 478 view text, and the 264 authorizer body, drops the delta trigger, swaps (SET SCHEMA on public, RENAME on isolated schemas, keeping the rollback heap on populated upgrades), then replays grants/triggers/view (still no domain_family predicate)/statistics/authorizer. fact_records_partition_cutover_test.go pins the shape and the cutover live proof previously enrolled in the partition_backfill scheduled group (retired with the partitionbackfill package in 531). Migrations `525_content_files_source_content_lower_trgm_idx.sql` and `526_content_entities_source_non_lockfile_trgm_idx.sql` (#12975) each add one concurrent partial trigram GIN index for unscoped content search: 525 indexes `content_files.content_lower` for non-lockfile files of at most 262144 bytes, and 526 indexes `content_entities.source_cache` for non-lockfile rows (`COALESCE(metadata->>'lockfile', 'false') <> 'true'`). The predicates are single-sourced in `content_search_source_predicate.go` and emitted verbatim by the query, every expression is IMMUTABLE on PostgreSQL 18, and no readiness function gates on either index: until a build is valid the same statements run correctly, only slower, on the full 177 and 004 indexes. The 525 build detoasts each row once to test `octet_length(content_lower)`; watch it with `pg_stat_progress_create_index`. Migrations `527_graph_node_owner_cloud_resource_attrs_gin_idx.sql` and `528_graph_node_owner_cloud_resource_attrs_trgm_idx.sql` (#12976) concurrently add partial `jsonb_path_ops` and `gin_trgm_ops` GIN indexes over allowlisted non-secret `graph_node_owner.winning_row->'attributes'` (`WHERE winning_row->>'resource_type' IS NOT NULL AND winning_row ? 'attributes'`) for `attributes`, `attribute_prefix`, and `q` attribute-value filtering without blocking writers. Migration `529_drop_fact_work_item_leases_and_obsolete_triggers.sql` (#12918 PR 3, Stage 5 of #11935) drops the retired `fact_work_item_leases` table (`322`–`326`) and obsolete rolling-upgrade triggers/functions on `fact_work_items` (`088` `fact_work_items_container_image_identity_claim_epoch_advance`, `096` x3 provenance-edge upgrade guards) and `fact_records` (`088`'s two superseded statement triggers), while keeping permanent write-stops (`092`, `358`, `513` legacy v1 row guard), `338` supports dirty triggers (retired when `#12921` removes the supports backfill), live runtime triggers (`092` `ingestion_scopes_container_image_identity_state_reset`), and the cold-table `container_image_identity_cutover_marker_guard` intact; pure `IF EXISTS` DDL (`#7961`). Migration `530_container_image_identity_current_supports_domain_family.sql` (#12920) recreates `container_image_identity_current_supports` as migration 478's exact view text plus `domain_family = 'reducer_derived'` in the legacy arm's MATERIALIZED scan (the arm only reads `reducer_container_image_identity`, which `fact_domain_family()` maps to `reducer_derived`), pruning execution from all 8 `fact_records` leaves to `fact_records_reducer_derived` with identical columns, order, rows, and `security_invoker = true`; 524 deferred the predicate until reader roles held `SELECT (domain_family)` (eshu-api#876), and callers without that column grant fail closed with `42501`. Migration `531_drop_fact_records_partition_cutover_scaffolding.sql` (#12920, post-soak) drops every #11944 cutover-only object left by 517/517b/524 (`fact_records_partition_delta`, `fact_records_partition_backfill_markers`, `fact_records_partition_backfill_progress`, `fact_records_capture_partition_delta()`, the probed delta trigger, isolated `fact_records_partition_shadow` and `fact_records_cutover_old`, and on public the `eshu_partition_cutover_old` and `eshu_partition_stage` schemas with their contents) behind a fail-closed guard that refuses unless live `fact_records` is already partitioned; every drop is `IF EXISTS`, so re-apply is a no-op.

Migration `488_aws_freshness_triggers_not_before.sql` (#12470) adds a nullable `not_before` column to `aws_freshness_triggers`. The workflow coordinator sets it when it returns a claimed trigger to `queued` because a component activation could not admit a work item yet, and `ClaimQueuedTriggers` skips a row until its claim time reaches `not_before`. The column has no default, so the `ALTER` changes only the catalog.

Rolling the workflow coordinator back to a binary from before #12470 is safe for the schema (the column is additive), but that binary claims `queued` rows without the `not_before` filter and fails any trigger no in-tree instance authorizes as `unauthorized_target`. Rows deferred at rollback time (at most one bucket's worth: 1h by default, 24h at most) are failed instead of waiting; the next delivery for the same freshness key or the next scheduled scan covers them. Migrations `489_relationship_reference_candidate_keys_reference_tokens.sql`, `490_relationship_reference_candidate_keys_pre_v3_idx.sql`, and `491_relationship_reference_candidate_keys_tokens_gin_idx.sql` (#12533) add `reference_tokens TEXT[] NOT NULL DEFAULT '{}'::text[]` to `relationship_reference_candidate_keys` plus sole-statement `CONCURRENTLY` partial indexes `relationship_reference_candidate_keys_pre_v3_idx` (`WHERE keys_version < 3`) for Pass 1 backfill and `relationship_reference_candidate_keys_tokens_gin_idx` (`USING gin (reference_tokens) WITH (fastupdate = off) WHERE keys_version >= 3`) for keyed Query B exact-token overlap (`&&`). Migrations `532a`–`532k` (#12920, Stage 5 of #11935) concurrently drop (`DROP INDEX CONCURRENTLY IF EXISTS`, sole statement per file) the 6 write-stopped `fact_records_reducer_derived` indexes (`fact_records_supply_chain_impact_active_scan_idx`, `fact_records_supply_chain_impact_winners_keyed_idx`, `fact_records_container_image_identity_{digest,ref,outcome,legacy_cleanup}_idx`), the 2 unblocked `fact_records_kubernetes_runtime` indexes (`fact_records_kubernetes_live_{pod_template_object,namespace_lookup}_idx`, both cut over to `kubernetes_live_objects_current`), and the post-524 split ~13 GB trigram GIN leaves (`fact_records_anchor_payload_trgm_idx_{code,cloud_infra}` plus defensive no-op `fact_records_anchor_payload_trgm_idx`; anchor-scoped reads use `relationship_reference_candidate_keys_tokens_gin_idx` v3). Shipped `003`/`075`/`088`/`291`/`360`/`406`/`428` stay byte-identical per #7002. Migration `533_identity_bootstrap_envelope_present.sql` (#12822) adds `envelope_present BOOLEAN GENERATED ALWAYS AS (sealed_credential <> '') STORED` on `identity_bootstrap_credentials` so the login and reopen-setup paths gate on the stored generated column and need no `SELECT (sealed_credential)` privilege (DDL only per #7961; `STORED` is explicit because PostgreSQL 18 otherwise defaults generated columns to `VIRTUAL`). Migration `535_config_state_drift_repo_reopen_pending.sql` (#12248) adds `config_state_drift_repo_reopen_pending` (`scope_id` PK `ON DELETE CASCADE` from `ingestion_scopes`, `generation_id`, `attempt_count`, `next_retry_at`, `last_error`) plus the `(next_retry_at, scope_id)` due-claim index, so a failed KindRepository reopen trigger leaves a durable marker the catch-up sweep retries instead of losing the reopen on an idle repository. Migration `536_scope_retirements.sql` (#12770) adds the DDL-only `scope_retirements` tombstone table (no FK to `ingestion_scopes`) with open-scope unique and pending-claim partial indexes for standalone non-repository collector scope retirement. Migration `541_cross_scope_ack_trigger_reset_replay_baseline.sql` (#11184) replaces `enforce_cross_scope_required_replay()` so the 365 cross-scope ACK trigger resets `replay_attempt_baseline` alongside `attempt_count` (pure function DDL, zero table lock). Migration `542_fact_domain_family_security_alert_scanning_coverage.sql` (#13065) replaces `fact_domain_family(TEXT)` (`CREATE OR REPLACE FUNCTION`, metadata-only, zero locks/rewrites/DML) to map `security_alert.scanning_coverage` to `supply_chain` (36 `supply_chain` kinds, 268 total across 8 fixed families). Migration `543_cross_scope_ack_trigger_preserve_dead_letter.sql` (#11159) adds the leading `dead_letter` arm to `enforce_cross_scope_required_replay()` so a flagged row dead-lettering in an unsafe class keeps `cross_scope_replay_required` for its owed force-replay (pure function DDL, zero table lock; unsafe preservation requires schema `543` — running the new binary on pre-`543` schema `541` silently degrades to the old flag-clearing trigger behavior). Migration `544_ingestion_scopes_security_alert_active_idx.sql` (#9071) concurrently adds the sole-statement partial expression B-tree index `ingestion_scopes_security_alert_active_idx` on `ingestion_scopes ((payload->>'instance_id'), scope_id) WHERE collector_kind = 'security_alert' AND active_generation_id IS NOT NULL` (`SHARE UPDATE EXCLUSIVE`, zero table write lock) backing `storage/postgres/security/alerts/retirement.Reader.RetirementCandidates` for orphaned security-alert scope detection across deleted, renamed, and split targets. Migration `545_drop_retired_supply_chain_impact_audit_and_supports_dirty.sql` (#12921 Wave 4, floor >= 919f2a7a38) drops the retired `supply_chain_impact_winners_audit_sweep` (335) and `supply_chain_impact_finding_supports_dirty` (338) tables, the two 338 `fact_records` dirty triggers on the parent and every 524 partition, and `supply_chain_impact_finding_supports_mark_dirty()`; pure catalog-guarded DDL via `current_schema()` (#7961), preserving `supply_chain_impact_finding_supports_backfill` for the #12366 KEV fill and Stage 2B-1 owner-scope v2 markers. Migration `546_relationship_generations_active_idx.sql` (#10825) concurrently adds the sole-statement partial covering B-tree index `relationship_generations_active_generation_idx` on `relationship_generations (generation_id, scope) WHERE status = 'active'` (`SHARE UPDATE EXCLUSIVE`, zero table write lock) backing active-generation `resolved_relationships` joins across repository summary dependency counts, repository relationship and deployment-evidence read models (covering `g.scope` without scattered heap fetches), corpus-fence/by-repos reads, Terraform module readers, and active-generation wait checks. Migrations `547_fact_work_items_reducer_active_claim_idx.sql` and `548_fact_work_items_reducer_live_fence_idx.sql` (#11941) concurrently add sole-statement partial B-tree indexes `fact_work_items_reducer_active_claim_idx` on `fact_work_items (domain, status, visible_at) WHERE stage = 'reducer' AND status IN ('pending', 'retrying', 'claimed', 'running')` and `fact_work_items_reducer_live_fence_idx` on `fact_work_items (status) WHERE stage = 'reducer' AND status IN ('claimed', 'running')` (`SHARE UPDATE EXCLUSIVE`, zero table write lock) backing the reducer batch claim's `active_reducer_work` and `live_fence_keys` scans over only claim-eligible and live-lease rows instead of the non-partial status indexes over a ~97.5% terminal table. Migration `549_ingestion_scopes_active_gen_scope_cover_idx.sql` (#11941) concurrently adds the sole-statement covering partial B-tree index `ingestion_scopes_active_gen_scope_cover_idx` on `ingestion_scopes (active_generation_id) INCLUDE (scope_id) WHERE active_generation_id IS NOT NULL` so the stale gate's active-scope `(active_generation_id, scope_id)` read runs as an Index Only Scan instead of a sequential scan of the wide heap; uniqueness stays owned by `ingestion_scopes_active_generation_idx`. Migration `550_drop_fact_work_items_reducer_conflict_claim_idx.sql` (#11941) concurrently drops `fact_work_items_reducer_conflict_claim_idx` (005), superseded by `fact_work_items_reducer_live_lease_uniq` plus `live_fence_keys`, keeping `fact_work_items` at 15 indexes (14 + 2 - 1); shipped `005` stays byte-identical per #7002. Migration `551_vulnerability_nvd_baseline_controls.sql` (#10829) adds `vulnerability_nvd_baseline_controls`, the single-writer per-run operator pause/resume controls table written exclusively by the admin pause/resume routes (`PRIMARY KEY (baseline_run_id)`, no secondary indexes, no triggers, zero locks on existing tables) so operators can hold the NVD baseline loader at its current checkpoint (`baseline_paused`) and resume from that exact position without redeploying configuration. Migration `552_repository_retirement_runner_claim.sql` (#10822 S1) adds the repository retirement runner claim columns on `repository_retirements` (`fenced_at`, `lease_epoch`, `takeover_at`, `plan_hash`): pure additive, metadata-only DDL with constant defaults or NULL, zero triggers and zero backfills, so a pre-552 binary never names the columns and binary rollback is safe. Migration `553_supply_chain_impact_winners_enrichment_first_carry_anchor.sql` (#13189) adds three nullable catalog-only columns (`anchor_generation_id TEXT`, `anchor_ingested_at TIMESTAMPTZ`, `anchor_fact_id TEXT`; no default, no backfill, no CHECK, no FKs, no index) to `supply_chain_impact_winners_enrichment_first_carry` (`359` stays byte-identical per `#7002`) so the resweep carry writer freezes the enrichment generation anchor once per value episode alongside `first_carried_at`, keeping pre-553 rows `NULL` until their next value flip; a pre-553 binary's 4-column `INSERT` still succeeds on schema `553`, but rolling back across `553` (or running mixed pre/post-553 reducers) across an intervening EPSS rescore leaves that flipped row's anchor pointing at the prior episode until its next value flip because the pre-553 `ON CONFLICT` tail updates only `value_identity` and `first_carried_at`. Migrations `554a_scanner_attempt_run_id.sql` and `554b_scanner_workflow_v1_authority.sql` (#13294, public-only, split per #7961) add the additive `run_id TEXT NOT NULL DEFAULT ''` column on `scanner_image_target_attempts` (`554a`), `eshu_security.validate_scanner_source_admission_v2` (accepting workflow.v1-sourced enabled producer keys and scanner `registry_domains` JSONB, failing closed on absent/inactive `scanner_authority_epochs`, with zero `public.collector_instances` or `public.workflow_*` reads), `eshu_security.sync_scanner_instance_authority_epoch_v1` (mirroring workflow.v1 instance active state into `scanner_authority_epochs` monotonically), and `eshu_security.record_scanner_attempt_status_v1` (decoupling `scanner_image_target_attempts` status transitions from the legacy `workflow_work_items` trigger with a monotonic terminal guard and server-side `clock_timestamp()`), register all three in `eshu_security.role_acl_inventory`, and grant `EXECUTE` to already-contracted active roles in an upgrade-safe block (`554b`; `240a`–`553` stay byte-identical per `#7002`). Migrations `555a_scanner_attempt_scan_generation_id.sql` and `555b_scanner_worker_producer_v2.sql` (#13319, public-only, split per `#7961`) add the additive `scan_generation_id TEXT NOT NULL DEFAULT ''` column on `scanner_image_target_attempts` (`555a`), the split claim-plane producer staging entrypoints `eshu_security.start_running_image_collection_v2` and `eshu_security.publish_running_image_generation_v2` (checking `scanner_authority_epochs` instead of `public.collector_instances`), and worker execution entrypoints `eshu_security.authorize_scanner_attempt_v2` (validating and returning the DB-pinned `attempt.scan_generation_id` along with core witnesses, epochs, and workflow.v1-sourced `registry_domains` hashes) and `eshu_security.record_scanner_scan_result_v1` (writing immutable `scanner_image_scan_results` receipts with zero reads or writes against `collector_instances` or `workflow_*`), register all four in `eshu_security.role_acl_inventory`, and grant `EXECUTE` to already-contracted active `typed-source-producer` and `runtime-writer` roles in an upgrade-safe block (`555b`). Migration `556_collector_scope_cursors.sql` adds `collector_scope_cursors`, the generic per-`(collector_instance_id, collector_kind, scope_id)` CAS-fenced cursor table for non-Git satellite collectors (`CREATE TABLE IF NOT EXISTS`, non-public-only, zero DML, zero secondary indexes, zero triggers, bounded opaque cursor/ETag/serial/generation/metadata `CHECK` constraints with 4224-byte `metadata::text` headroom over the 4096-byte compact Go JSON cap; see `../collectorcursor/README.md`).

## Verification

```bash
cd go && go test ./internal/storage/postgres/migrations -count=1
cd go && go test ./internal/storage/postgres/... -count=1
```
