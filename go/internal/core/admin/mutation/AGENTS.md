# AGENTS — internal/core/admin/mutation

Scoped rules for the admin mutation mounts and grant manifests. Load
`golang-engineering` and `postgres-rigor`.

## Read first

1. `doc.go` — package contract.
2. `grant.go` — the `Grant` row and what `Grant.Statement` refuses.
3. `operation.go` — the registry.
4. `retire_unclaimed.go`, `acknowledge.go`, `replay.go`, `reopen.go`,
   `refinalize.go`, `recover_generations.go`, `backfill.go`,
   `dead_letter.go`, `skip.go`, `reindex.go`, `repository_retirements.go`,
   `repository_retirements_purge.go` — the mounts and their
   manifests; `replay_ledger.go` — the `admin_replay_requests` rows every
   keyed operation shares; `reader.go` — the collector-failure reader and
   its manifest; `header-keyed-operations.md` — the four header-keyed
   manifests and their residuals; `repository-retirements.md` — the
   retirement manifest, its triggers, cascade, stages and residuals.
5. `probe.go`, `probe_read.go`, `probe_evaluate.go` — the schema probe:
   surface, its only SQL, and the pure evaluation.
6. `go/internal/query/admin/mutation_mounts.go` — the guarded mounts this
   package composes.
7. `replay_triggers_test.go` — the write-trigger accounting and its
   exemptions.

## Invariants

- **One privilege per row.** Merge columns into the row for that object and
  privilege; never split one privilege across rows.
- **Column-level on tables.** `Grant.Statement` refuses a SELECT, INSERT or
  UPDATE table row without columns. On `collector_instances` and
  `workflow_work_items` no role may read `configuration`,
  `last_failure_message` or `last_failure_status_code`.
- **DELETE rows are whole-table, name no columns, and exist only where
  core's statement deletes.** PostgreSQL has no column DELETE, so
  `Grant.Statement` refuses a DELETE row with columns.
  A hermetic test in `operation_test.go` pins DELETE to three operations:
  refinalize and recover_generations on `fact_work_items`,
  `graph_projection_phase_state` and `shared_projection_acceptance`, and
  repository_retirements on exactly its 40 tables. Never add UPDATE,
  TRUNCATE, MAINTAIN or another table-level privilege to authorize a lock.
- **The refinalize fence is a table lock.** Core's claim fence is
  `LOCK TABLE fact_work_items IN EXCLUSIVE MODE`; no advisory lock exists on
  the path. Only the table-level DELETE row lets the role take it. The
  retirement fence takes the same lock, after advisory keys that need no
  grant, through the same row. Do not
  replace it with a SECURITY DEFINER helper or a rewrite of core's SQL here:
  that is a core change and an owner decision.
- **Separate audit role.** No operation manifest touches
  `governance_audit_events`; the audit manifest touches nothing else.
- **No configuration, ever.** The acknowledge mount and the reader use
  `pgstorage.NewProjectedTerminalFailureAckStore`, never
  `pgstorage.NewTerminalFailureAckStore`,
  whose instance read selects `collector_instances.configuration`. A
  not-current projection is a 500, never a default.
- **The acknowledge role reads what it writes.** The upsert's `DO UPDATE`
  reads every `EXCLUDED` column, so SELECT on all 11 acknowledgement columns,
  `reason` and `actor_id_hash` included, is measured as necessary. Do not
  rewrite core's upsert to hide them. The reader never holds `actor_id_hash`.
- **Idempotency key rules stay core's.** Replay, reopen and
  recover_generations require the body `idempotency_key`. Backfill,
  dead_letter, skip and reindex take an optional `Idempotency-Key` header
  and run no ledger statement without it. A mount never relaxes, requires,
  or strips either one.
- **The header-keyed manifests are column-level only.** Backfill,
  dead_letter, skip and reindex hold no table-level privilege, no DELETE
  row and no lock authority; none of them opens a transaction or takes
  `LOCK TABLE`.
- **The catalog matchers are the only payload readers.** The reindex and
  repository_retirements `ingestion_scopes` SELECT rows name `payload`
  because core's catalog matcher reads it. A hermetic test in
  `header_key_test.go` fails if any other row reads a payload column.
- **A sequence row grants USAGE only.** `ObjectSequence` exists for the
  retirement fence's reset trigger, whose body calls `nextval`. Never add
  another privilege on a sequence; `setval` stays denied.
- **A function row grants EXECUTE only.** `ObjectFunction` carries one
  signature (argument type names in `Columns`, each one identifier) and
  names no trigger. It exists for reader manifests whose statements call a
  SQL function; the probe keys it by `to_regprocedure` and reports misses
  with `Relation` the signature text.
- **The retirement route is multi-transaction.** The mark, the fence and
  each repository's purge commit separately, so a missing grant after the
  mark leaves an open `pending/fenced` tombstone that gates the
  repository's ingest until a same-key re-post completes it. Its live proof
  derives each denied unit's stage from durable state, and a cascade
  census pins the three user DELETE triggers on cascaded children; a new
  one turns it red. The manifest holds no row for the cascaded
  `fact_records` invoker trigger because PostgreSQL 18 fires it as the
  table owner; it fails the census below 18, and no row may be added for
  the pre-18 case (necessity would fail on 18). See
  `repository-retirements.md`, Cascade.
- **Keyed skip reads the generation.** A keyed skip resolves the selector
  and its active generation before the claim, so its manifest holds
  `scope_generations` SELECT and `ingestion_scopes(active_generation_id)`.
  A keyless skip needs neither; the live proof shows both directions.
- **The four header-keyed live proofs are enrolled like their siblings.**
  Their files carry the `//eshu:readiness` marker, and the generated
  ledger rows replay them in the scheduled `live-postgres-readiness`
  workflow. The required `go-core` job runs all 15 mutation live proofs on
  every PR through `scripts/run-coreserve-live-consumer.sh`. Regenerate
  with `scripts/generate-live-postgres-readiness.py`; never hand-edit.
- **The registry lists only proven operations.** Add an operation together
  with its live least-privilege scenario. Never add a placeholder row: an
  empty manifest reads as "needs nothing".
- **Manifest edits need live evidence.** Change a row only with the live
  proof green: sufficient in `force_generic_plan`, `force_custom_plan` and
  `auto`, and every column unit necessary under `force_generic_plan`
  (a unit retired by an applied migration is proven unneeded instead).
- **Pin `plan_cache_mode`.** A fresh database under `auto` uses custom plans
  and hides trigger privilege needs that appear after the switch to a generic
  plan. Minimality runs under `force_generic_plan` only.
- **The registrations row outlives its necessity on purpose.** The
  `scanner_advisory_public_registrations` row carries
  `RetiredBy: "372_scanner_public_advisory_completion_guard_when.sql"` and
  stays until eshu#11800's migration 372 is applied in every target
  environment. Do not delete it before then: a satellite on an unmigrated
  database fails with 42501 under a generic plan. The live proof checks a
  `RetiredBy` unit in the inverse direction when the ledger
  (`eshu_schema_migrations`) records the migration: the retire must succeed
  without it. A last subtest puts back 260's unscoped trigger and requires
  the unit again. `TestManifestRetiredRowsNameEmbeddedMigrations` pins
  `RetiredBy` to that one row and to an embedded file.
- **`RetiredBy` is a bare migration file name.** `Grant.Statement` refuses a
  path or a name without `.sql`. It never changes the rendered GRANT.
  Remove the row, and its `RetiredBy`, in its own PR once every target
  environment has applied the migration.
- **Seed through the coordinator.** The collector-failure proofs make every
  projection current with the coordinator repair sweep and assert the
  hosted row's `extension_hosted` is TRUE before any request.
- **Seed every trigger path.** The retire proof must seed a
  `scanner_worker` instance with a scanner image attempt chain, or the
  attempt trigger's rows look unneeded.
- **Account for triggers.** A new INSERT or UPDATE trigger on a table a
  manifest writes turns the trigger-accounting test red. Reassess the
  manifest; do not edit the expected set by hand. Every operation except
  the retire and the acknowledgement uses `requireWriteTriggersAccounted`,
  which also covers INSERT triggers, and DELETE triggers for a DELETE row,
  and takes catalog-checked exemptions (definer, columns, when, fires) for
  triggers that need no privilege. A columns exemption never covers a
  trigger reached through INSERT or DELETE. Change a pinned trigger text or body
  hash only after reassessing the manifest against the new definition.
- **The ledger rows are shared.** Replay, reopen, recover_generations,
  backfill, dead_letter, skip and reindex append the same
  `replayLedgerGrants`; repository_retirements holds none. Change them in one place, and only with all seven
  live proofs green; the necessity scenario must claim one key twice,
  because three SELECT units serve only the duplicate read.
- **Two refinalize roles.** recover_generations is
  `slices.Concat(refinalizeGrants, replayLedgerGrants)`; never append onto
  `refinalizeGrants` in place. The refinalize role holds no ledger row.
- **The reopen fence column is `ingested_at`.** The rollover fence's
  `FOR UPDATE` needs UPDATE on one `ingestion_scopes` column. Never widen
  it, and never pick `active_generation_id`.
- **No behavior here.** Mounts compose core's handler, store and guard. No
  GRANT, DDL, write, auth injection, telemetry, or retry belongs in this
  package. The only SQL is the probe's at most four fixed read-only statements in
  `probe_read.go`; keep them SELECTs, keep the transaction read-only, and
  review any edit there against that rule. A hermetic fake-driver test
  (`TestProbeSchemaBeginsReadOnlyRepeatableReadTransaction`) fails if the
  transaction loses `ReadOnly` or repeatable-read isolation.
- **OID privilege forms only.** The probe calls `has_schema_privilege`,
  `has_column_privilege`, `has_table_privilege` and `has_sequence_privilege`
  with OIDs from catalog joins. The name forms, and
  `to_regclass`, raise 42501 for a role without schema USAGE.
- **Ledger expectations come from the embed.** Derive them from
  `migrations.BootstrapDefinitions` and `migrations.Checksum`. Never write a
  migration count, number or path into the probe.
- **Shapes are generated.** `shapes_generated.go` comes from
  `TestRelationShapesRegenerateLive -update-shapes`. Never hand-edit it; on a
  rebase conflict, regenerate.
- **Unknown is not fatal.** A ledger path the library does not embed, or a
  changed checksum, is `SchemaUnknown`. Do not promote it to incompatible
  here; the host owns that policy.
- **A probed role holds its manifest plus `SchemaProbeGrants`.** That
  includes the audit role. Do not fold the probe rows into a manifest.
- **Every test passes with a DSN set.** `go-core` runs this whole package
  on an owned PostgreSQL 18 fixture (`scripts/run-coreserve-live-consumer.sh`)
  and fails on any skip or fail, hermetic tests included. A func
  Test...Live( name in this directory enrols a live proof, and one in a
  subdirectory fails the inventory closed. Never add a skip path beyond the
  blank-DSN skip in `openLiveDatabase` to make CI green.

## Anti-patterns

- A table-level grant other than a DELETE row core's statement needs, or
  "grant what the core writer has", to make a test pass.
- Adding a registry row for an operation that has no live proof yet.
- Injecting the shared auth context inside a mount. The host authenticates
  and injects it.
- Serializing calls, shrinking pools, or retrying to hide a permission
  failure. The manifest carries the grant.
- Granting `configuration` or a table-level SELECT to make the projected
  store pass. Let the coordinator repair sweep run instead.
- Putting mount behavior in `go/coreserve`. It re-exports this package.
- Classifying migration SQL, or hand-keeping a per-operation migration
  floor, in the probe. A forgotten bump passes silently.
- A SECURITY DEFINER helper or a migration to make the probe work. It reads
  the catalog as the lane role.

## Failure modes and how to debug

- Symptom: a lane answers 500 and the store error names "permission denied"
  (SQLSTATE 42501). Cause: the role is missing a manifest row, often a
  trigger row that only a generic plan needs. Fix: compare the role's grants
  with the manifest, for example with `has_column_privilege`.
- Symptom: the trigger-accounting test fails after a migration. Cause: a new
  INSERT, UPDATE or DELETE trigger on a written table, or a changed trigger
  an exemption pins. Fix: find what its function reads and
  writes, add rows under live proof, or re-justify the exemption against
  the new text.
- Symptom: the shape coverage test in shapes_test.go or
  `TestRelationShapesRegenerateLive` fails. Cause: a manifest column was
  added or removed, or a migration changed a manifest column. Fix:
  regenerate with `-update-shapes` and review the diff. A type change is
  breaking for a satellite on an older pin.
- Symptom: the acknowledge route or a collector-failure read answers 500
  and the span names "collector instance projection is not current". Cause:
  an enabled instance's configuration changed without its projection (an
  older coordinator or a direct write), or a fenced owned row. Fix: let the
  coordinator's repair sweep run; see
  `go/internal/storage/postgres/terminal-failure-acknowledgement.md`.
- Symptom: a probe reports `incompatible` with `LedgerRead` false. Cause:
  the role lacks `SchemaProbeGrants`, or the database has no ledger (an
  untracked bootstrap). Fix: grant the probe rows, or bootstrap through the
  tracked executor.
- Symptom: `go-core` fails at the live step with
  `admin mutation live proofs failed: <Test>: skipped` (or `failed`, or
  `pass events=0`). Cause: a test in this package skipped, failed, or did
  not run on the fixture; a migration that changes a manifest column also
  fails the shapes proof here. Fix the test or regenerate; the gate is fail
  closed on purpose. Reproduce with
  `bash scripts/run-coreserve-live-consumer.sh mutation-local`.
