# core/admin/mutation

## Purpose

This package lets a host outside core-api serve one admin mutation at a
time, over a writer pool that holds only what that mutation needs. It
exports two things for each operation: a mount that registers core's own
handler for the route, and a grant manifest that says which PostgreSQL
privileges the operation's role must hold. A read-only schema probe lets the
host check at boot, as that role, that the database fits the manifest. The eshu-api satellite is the
first host (eshu-hq/eshu#11666, eshu-hq/eshu-api#69). Its writer-pool
scaffold keys each pool by the same operation name this package uses.

## Ownership boundary

- The handler, store, SQL, auth guard and audit events stay in
  `go/internal/query/admin` and `go/internal/storage/postgres`. A mount here
  wires them together and adds no behavior.
- The manifests are data. The package runs no GRANT, no DDL and no write,
  and creates no role. The host's role provisioning renders each row with
  `Grant.Statement` and applies it. The only SQL is the schema probe's three
  fixed read-only statements in `probe_read.go`.
- Nothing under `go/internal/query` imports this package.
  A later change is planned to re-export it from `go/coreserve`.

## Exported surface

| Name | What it is |
| --- | --- |
| `Deps` | `DB` (the operation's writer pool), `Audit` (the audit appender), `Instruments` |
| `Grant`, `Privilege`, `ObjectKind` | One privilege on one object; `Grant.Statement` renders it |
| `Operation`, `OperationID`, `Operations` | The registry of operations with a live least-privilege proof |
| `WorkflowRetireUnclaimed`, `MountWorkflowRetireUnclaimed` | The never-claimed work item retirement (eshu-hq/eshu-api#336) |
| `AuditAppendGrants` | The manifest of the separate audit role |
| `ProbeSchema`, `SchemaProbeGrants`, `ErrSchemaProbeInput` | The read-only schema probe and the rows every probed role also holds |
| `SchemaReport`, `SchemaFinding`, `SchemaVerdict`, `SchemaFindingKind` | The probe's result, as data |

`Operations`, `AuditAppendGrants` and `SchemaProbeGrants` return deep copies.

## Manifests

All rows are in schema `public`. A row with a trigger exists because that
SECURITY INVOKER trigger function runs as the operation's role.

`workflow_retire_unclaimed` (POST `/api/v0/admin/workflow-retire-unclaimed`,
audits):

| Object | Privilege | Columns | Needed by |
| --- | --- | --- | --- |
| schema `public` | USAGE | | every statement |
| `collector_instances` | SELECT | `collector_kind`, `deactivated_at`, `enabled`, `instance_id` | gate probe and the active recheck |
| `workflow_work_items` | SELECT | `attempt_count`, `collector_instance_id`, `collector_kind`, `current_claim_id`, `scope_id`, `status`, `updated_at`, `work_item_id` | candidate select, recheck, RETURNING |
| `workflow_work_items` | UPDATE | `current_claim_id`, `current_owner_id`, `last_failure_class`, `last_failure_message`, `last_failure_operation`, `last_failure_terminal`, `lease_expires_at`, `status`, `updated_at` | the retire UPDATE and its row lock |
| `scanner_advisory_public_registrations` | SELECT | `active`, `advisory_scope_id`, `collector_instance_id` | trigger `scanner_public_advisory_completion_guard`, under a generic plan, until migration 372 (`RetiredBy`) |
| `scanner_image_target_attempts` | SELECT | `scan_scope_id`, `work_item_id` | trigger `workflow_scanner_image_attempt_state` |
| `scanner_image_target_attempts` | UPDATE | `finished_at`, `status` | trigger `workflow_scanner_image_attempt_state` |

The role can write `last_failure_message` but cannot read it, and it cannot
read `configuration` or `last_failure_status_code`.

The `scanner_advisory_public_registrations` row is kept until eshu#11800's
migration 372 (which scopes the completion guard trigger with a WHEN clause)
is applied in every target environment. The row carries
`RetiredBy: "372_scanner_public_advisory_completion_guard_when.sql"`.
`RetiredBy` does not change the rendered GRANT, so a host still grants the
row. On a database whose `eshu_schema_migrations` ledger records 372, the
live proof requires the retire to succeed without the row. A last subtest
puts back 260's unscoped trigger and requires the row again.

Audit append (the separate audit role):

| Object | Privilege | Columns | Needed by |
| --- | --- | --- | --- |
| schema `public` | USAGE | | the insert |
| `governance_audit_events` | INSERT | the 15 columns the governance audit store inserts | the insert |
| `governance_audit_events` | SELECT | `event_id` | the `ON CONFLICT (event_id)` target |

## Schema probe

`ProbeSchema(ctx, db, grants)` runs as the role `db` connects as. A host
calls it at boot for each ON lane with that lane's manifest, over that
lane's own pool, and maps the verdict to its own policy. The probe holds no
policy and emits no signal.

Every probed role holds `SchemaProbeGrants` on top of its manifest, the
audit role included:

| Object | Privilege | Columns | Needed by |
| --- | --- | --- | --- |
| schema `public` | USAGE | | the ledger read |
| `eshu_schema_migrations` | SELECT | `checksum_sha256`, `path`, `variant` | the ledger read |

It checks the manifest plus those rows:

- Each schema exists and the role holds USAGE on it.
- Each table exists in its schema (ordinary or partitioned). Each named
  column exists with the canonical type in `shapes_generated.go`
  (`namespace.typname`, plus `/typmod=N` when a modifier is set). Extra
  columns are ignored.
- The role holds each granted privilege on each named column. A superuser
  or a table-level grant passes: the probe proves sufficiency, not
  minimality.
- For an INSERT row, no other column of the table is NOT NULL without a
  default, identity or generation.
- The ledger holds a row for every migration `migrations.BootstrapDefinitions`
  embeds. A full row's checksum must be current or an accepted alias
  (`migrations.IsSupersededChecksum`); a migration with only a non-full
  variant row counts as applied.

Verdicts:

| Verdict | When |
| --- | --- |
| `incompatible` | A schema, table, column, column type, privilege or embedded migration is missing or wrong, an INSERT would need another column, or the ledger could not be read |
| `unknown` | Only the ledger differs: a path the library does not embed (a later trigger, function or data migration), or a changed full checksum |
| `compatible` | Nothing above |

A database ahead of the library pin probes `unknown`; a library ahead of the
database probes `incompatible` until the migration runs, the same bar core's
own readiness sets. A database bootstrapped without the migration tracker
has no ledger and probes `incompatible`. Findings are sorted, deduplicated
per column, and capped at 16 per migration kind. The report's
`MigrationsMissing`, `MigrationsChanged` and `MigrationsUnrecognized` totals
count every migration of their kind, past the cap.

The probe runs at most three fixed SELECT statements in one transaction
opened read-only at repeatable read and always rolled back. It reads
privileges through the OID forms of `has_schema_privilege` and
`has_column_privilege` over `pg_namespace`, `pg_class` and `pg_attribute`.
The name forms resolve through the schema and raise SQLSTATE 42501 for a role
without USAGE. It reads the ledger only when the catalog shows the role can,
so a missing grant is a finding, never a permission error. Input it refuses
before any SQL matches `ErrSchemaProbeInput`. A driver failure has fixed
text, `schema probe: <stage>: ...` through `boundederr`, with the cause
behind `errors.Is` and `errors.As`. `has_*_privilege` reads the catalog
cache rather than the transaction snapshot, so a grant that commits during
the probe can make one report mix two instants.

### Regenerating the shapes

`shapes_generated.go` holds exactly the columns `Operations`,
`AuditAppendGrants` and `SchemaProbeGrants` name. Regenerate it after a
manifest or a migration changes one of them, and on any rebase conflict.
Never edit or hand-merge it:

```bash
cd go
ESHU_POSTGRES_DSN='postgres://USER:PASS@HOST:PORT/postgres?sslmode=disable' \
ESHU_POSTGRES_DISPOSABLE=1 \
go test -count=1 -run TestRelationShapesRegenerateLive ./internal/core/admin/mutation/ -update-shapes
```

## Operational behavior

- A nil `Deps.DB` still mounts the route. A shared principal then gets
  core's 503 "admin store not configured", so a host never falls through to
  a relay by accident.
- The guard answers 503 when the request carries no auth context and 403 for
  a scoped token, a browser session, or a shared context without all
  scopes. Neither path runs SQL or appends audit.
- A grant the role lacks at request time fails the statement with SQLSTATE
  42501. The handler answers 500, changes no row, and appends no audit
  event: core's admission pin lists a store failure as a silent path.
- The guard trigger's privilege need depends on the plan shape. A custom
  plan folds its registration subquery away; a generic plan keeps it. Under
  the default `plan_cache_mode=auto` PostgreSQL can move to a generic plan
  once statistics or repeated runs favor it (seen after an ANALYZE), so a
  role missing that row can work on a fresh database and fail later.
- The trigger function `mark_scanner_image_target_attempt` has no pinned
  search path. A writer pool must keep `search_path` at `public`.
- No new metric, span, or log key. The retire counter
  `eshu_dp_workflow_unclaimed_retired_total` and its log line come from the
  store and reach the host through `Deps.Instruments`.

## Adding an operation

1. Write the live scenario first: seed the rows the operation touches,
   including rows that fire every trigger on the tables it updates.
2. Add the operation's file with its mount and manifest, and its row in the
   registry. Add the scenario to the coverage table in the tests.
3. Run the live proof. Sufficiency must pass in all three plan modes, and
   every column unit must be necessary under `force_generic_plan`. A row
   that a migration makes unneeded keeps its place with `RetiredBy` set to
   that migration's file name until every target environment has applied it.
4. Add only the privileges the operation needs to `Privilege`.

## Verification

```bash
cd go
go test -race -count=1 ./internal/core/admin/mutation/...
# Live proof against a disposable PostgreSQL server:
ESHU_POSTGRES_DSN='postgres://USER:PASS@HOST:PORT/postgres?sslmode=disable' \
ESHU_POSTGRES_DISPOSABLE=1 \
go test -count=1 -v -run 'Live' ./internal/core/admin/mutation/...
```

The live tests revoke PUBLIC's rights on schema `public` in their own
disposable database and create NOLOGIN roles, which are cluster-wide. They
drop the roles on cleanup.
