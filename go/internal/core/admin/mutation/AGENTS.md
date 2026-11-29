# AGENTS — internal/core/admin/mutation

Scoped rules for the admin mutation mounts and grant manifests. Load
`golang-engineering` and `postgres-rigor`.

## Read first

1. `doc.go` — package contract.
2. `grant.go` — the `Grant` row and what `Grant.Statement` refuses.
3. `operation.go` — the registry.
4. `retire_unclaimed.go` — the one mount and its manifest.
5. `go/internal/query/admin/mutation_mounts.go` — the guarded mounts this
   package composes.

## Invariants

- **One privilege per row.** Merge columns into the row for that object and
  privilege; never split one privilege across rows.
- **Column-level on tables.** `Grant.Statement` refuses a table row without
  columns. On `collector_instances` and `workflow_work_items` no role may
  read `configuration`, `last_failure_message` or `last_failure_status_code`.
- **Separate audit role.** No operation manifest touches
  `governance_audit_events`; the audit manifest touches nothing else.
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
- **Seed every trigger path.** The retire proof must seed a
  `scanner_worker` instance with a scanner image attempt chain, or the
  attempt trigger's rows look unneeded.
- **Account for triggers.** A new UPDATE trigger on a table a manifest
  updates turns the trigger-accounting test red. Reassess the manifest; do
  not edit the expected set by hand.
- **No behavior here.** Mounts compose core's handler, store and guard. No
  SQL, auth injection, telemetry, or retry belongs in this package.

## Anti-patterns

- A table-level grant, or "grant what the core writer has", to make a test
  pass.
- Adding a registry row for an operation that has no live proof yet.
- Injecting the shared auth context inside a mount. The host authenticates
  and injects it.
- Serializing calls, shrinking pools, or retrying to hide a permission
  failure. The manifest carries the grant.
- Putting mount behavior in `go/coreserve`. It re-exports this package.

## Failure modes and how to debug

- Symptom: a lane answers 500 and the store error names "permission denied"
  (SQLSTATE 42501). Cause: the role is missing a manifest row, often a
  trigger row that only a generic plan needs. Fix: compare the role's grants
  with the manifest, for example with `has_column_privilege`.
- Symptom: the trigger-accounting test fails after a migration. Cause: a new
  UPDATE trigger on an updated table. Fix: find what its function reads and
  writes, add rows under live proof.
