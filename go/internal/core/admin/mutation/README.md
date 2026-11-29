# core/admin/mutation

## Purpose

This package lets a host outside core-api serve one admin mutation at a
time, over a writer pool that holds only what that mutation needs. It
exports two things for each operation: a mount that registers core's own
handler for the route, and a grant manifest that says which PostgreSQL
privileges the operation's role must hold. The eshu-api satellite is the
first host (eshu-hq/eshu#11666, eshu-hq/eshu-api#69). Its writer-pool
scaffold keys each pool by the same operation name this package uses.

## Ownership boundary

- The handler, store, SQL, auth guard and audit events stay in
  `go/internal/query/admin` and `go/internal/storage/postgres`. A mount here
  wires them together and adds no behavior.
- The manifests are data. The package runs no GRANT and creates no role.
  The host's role provisioning renders each row with `Grant.Statement` and
  applies it.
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

`Operations` and `AuditAppendGrants` return deep copies.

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
go test -count=1 -v -run 'LeastPrivilegeLive' ./internal/core/admin/mutation/...
```

The live tests revoke PUBLIC's rights on schema `public` in their own
disposable database and create NOLOGIN roles, which are cluster-wide. They
drop the roles on cleanup.
