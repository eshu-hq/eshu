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
  `go/coreserve` re-exports every name in the table below as an identity
  alias or a one-line forwarder, so a host outside this module reaches it
  through that nested module's tagged surface.

## Exported surface

| Name | What it is |
| --- | --- |
| `Deps` | `DB` (the operation's writer pool), `Audit` (the audit appender), `Instruments` |
| `Grant`, `Privilege`, `ObjectKind` | One privilege on one object; `Grant.Statement` renders it |
| `Operation`, `OperationID`, `Operations` | The registry of operations with a live least-privilege proof |
| `WorkflowRetireUnclaimed`, `MountWorkflowRetireUnclaimed` | The never-claimed work item retirement (eshu-hq/eshu-api#336) |
| `CollectorFailuresAcknowledge`, `MountCollectorFailuresAcknowledge` | The collector terminal-failure acknowledgement (eshu-hq/eshu-api#320) |
| `NewCollectorFailureReader`, `CollectorFailureReadGrants` | The read-only store of the two collector-failure reads (#321, #322) and its role's manifest |
| `Replay`, `MountReplay` | The terminal fact work item replay (eshu-hq/eshu-api#331) |
| `Reopen`, `MountReopen` | The completed reducer and shared-projection work reopen (eshu-hq/eshu-api#330) |
| `AuditAppendGrants` | The manifest of the separate audit role |
| `ProbeSchema`, `SchemaProbeGrants`, `ErrSchemaProbeInput` | The read-only schema probe and the rows every probed role also holds |
| `SchemaReport`, `SchemaFinding`, `SchemaVerdict`, `SchemaFindingKind` | The probe's result, as data |

`Operations`, `AuditAppendGrants`, `CollectorFailureReadGrants` and
`SchemaProbeGrants` return deep copies.

## Manifests

All rows are in schema `public`. A row with a trigger exists because that
SECURITY INVOKER trigger function runs as the operation's role. A write
trigger that needs no privilege has no row; the live proof checks why
against the catalog (see [Write triggers](#write-triggers)).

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

`collector_failures_acknowledge` (POST
`/api/v0/admin/collector-failures/acknowledge`, audits):

| Object | Privilege | Columns | Needed by |
| --- | --- | --- | --- |
| schema `public` | USAGE | | every statement |
| `collector_instances` | SELECT | `collector_kind`, `deactivated_at`, `enabled`, `extension_hosted`, `instance_id`, `projection_current`, `scan_interval_ns` | the projected instance read, before the claim and in the transaction |
| `workflow_work_items` | SELECT | `collector_instance_id`, `collector_kind`, `last_failure_class`, `last_failure_operation`, `scope_id`, `status`, `updated_at`, `work_item_id` | the failure target read and its resolved-by probe |
| `collector_terminal_failure_acknowledgements` | INSERT | `acknowledged_at`, `actor_class`, `actor_id_hash`, `collector_instance_id`, `collector_kind`, `correlation_id`, `failure_at`, `failure_class`, `reason`, `scope_id`, `work_item_id` | the upsert |
| `collector_terminal_failure_acknowledgements` | SELECT | the same 11 columns | the upsert's conflict target and `EXCLUDED` reads |
| `collector_terminal_failure_acknowledgements` | UPDATE | `acknowledged_at`, `actor_class`, `actor_id_hash`, `correlation_id`, `failure_at`, `failure_class`, `reason`, `work_item_id` | the upsert's `DO UPDATE` |
| `admin_replay_requests` | INSERT | `created_at`, `idempotency_key`, `request_fingerprint`, `status` | the ledger claim |
| `admin_replay_requests` | SELECT | `idempotency_key`, `replayed_count`, `request_fingerprint`, `status`, `work_item_ids` | the claim's RETURNING clause, the duplicate load, the finalize predicate |
| `admin_replay_requests` | UPDATE | `completed_at`, `replayed_count`, `status`, `work_item_ids` | the finalize |

The store is `storage/postgres.NewProjectedTerminalFailureAckStore`: core's
acknowledgement store and transaction, with each instance's window and hosted
flag read from the migration 367 projection, so the role never reads
`configuration`. The ledger is core's admin store; one role and one pool serve
both. No trigger fires on either written table. The upsert's `ON CONFLICT DO
UPDATE` reads every `EXCLUDED` column, so the role can read the `reason` and
`actor_id_hash` it writes (measured: removing any of the 11 SELECT columns
fails the upsert with 42501 under a generic plan). It cannot read
`configuration`, the projection digest or version, `last_failure_message`,
`last_failure_status_code`, or the ledger's `reason_code`, `created_at` and
`completed_at`, and it can delete nothing. The body's `idempotency_key` stays
mandatory.

Collector-failure reader (`CollectorFailureReadGrants`, not an operation; the
store is `NewCollectorFailureReader`):

| Object | Privilege | Columns | Needed by |
| --- | --- | --- | --- |
| schema `public` | USAGE | | every statement |
| `collector_instances` | SELECT | the same 7 columns as the acknowledge row | the single-instance read and the hosted-sensitive acknowledgement read |
| `workflow_work_items` | SELECT | the same 8 columns as the acknowledge row | the failure list |
| `collector_terminal_failure_acknowledgements` | SELECT | `acknowledged_at`, `actor_class`, `collector_instance_id`, `collector_kind`, `correlation_id`, `failure_at`, `failure_class`, `reason`, `scope_id`, `work_item_id` | the acknowledgement list and the list's cover predicate |

The reader holds SELECT only and never `actor_id_hash`. It is built without a
transaction beginner, so it cannot acknowledge. A nil pool returns a literal
nil, so apilib's nil-store 503 applies. The host owns any standby check.

`replay` (POST `/api/v0/admin/replay`, audits):

| Object | Privilege | Columns | Needed by |
| --- | --- | --- | --- |
| schema `public` | USAGE | | every statement |
| `fact_work_items` | SELECT | `admission_wait_attempts`, `attempt_count`, `container_image_identity_v2_required`, `container_image_identity_v3_required`, `created_at`, `domain`, `failure_class`, `failure_details`, `failure_message`, `generation_id`, `last_requeue_reason`, `lease_owner`, `replay_attempt_baseline`, `scope_id`, `stage`, `status`, `updated_at`, `visible_at`, `work_item_id` | the explicit-id superseded and unsafe reads, the requeue's selection, lock and RETURNING |
| `fact_work_items` | UPDATE | `admission_wait_attempts`, `attempt_count`, `claim_until`, `container_image_identity_v2_authorized_status`, `container_image_identity_v3_authorized_status`, `failure_class`, `failure_details`, `failure_message`, `last_requeue_reason`, `lease_owner`, `next_attempt_at`, `reopened_at`, `replay_attempt_baseline`, `source_paced_waits`, `status`, `updated_at`, `visible_at` | the requeue UPDATE and its row lock |
| `scope_generations` | SELECT | `generation_id`, `status` | the superseded-generation fence |
| `fact_replay_events` | INSERT | `created_at`, `failure_class`, `generation_id`, `operator_note`, `prior_admission_wait_attempts`, `replay_attempt_baseline`, `replay_event_id`, `scope_id`, `work_item_id` | one event per replayed row |
| `admin_replay_requests` | INSERT, SELECT, UPDATE | the [ledger rows](#shared-ledger-rows) | the key claim, duplicate read and finalize |

`reopen` (POST `/api/v0/admin/reopen`, audits):

| Object | Privilege | Columns | Needed by |
| --- | --- | --- | --- |
| schema `public` | USAGE | | every statement |
| `ingestion_scopes` | SELECT | `active_generation_id`, `scope_id`, `source_key` | the scope selector, the active-generation resolve, the fence |
| `ingestion_scopes` | UPDATE | `ingested_at` | the rollover fence's `FOR UPDATE` row lock only |
| `scope_generations` | SELECT | `generation_id`, `ingested_at`, `scope_id` | the active-generation resolve |
| `fact_work_items` | SELECT | `container_image_identity_v2_required`, `container_image_identity_v3_required`, `domain`, `generation_id`, `scope_id`, `stage`, `status`, `updated_at`, `work_item_id` | the reducer candidates, lock and re-check |
| `fact_work_items` | UPDATE | `attempt_count`, `claim_until`, `container_image_identity_v2_authorized_status`, `container_image_identity_v3_authorized_status`, `failure_class`, `failure_details`, `failure_message`, `last_requeue_reason`, `lease_owner`, `next_attempt_at`, `reopened_at`, `status`, `updated_at`, `visible_at` | the reset of succeeded reducer rows to pending |
| `shared_projection_intents` | SELECT | `acceptance_unit_id`, `completed_at`, `created_at`, `intent_id`, `projection_domain`, `scope_id`, `source_run_id` | the intent candidates and lock |
| `shared_projection_intents` | UPDATE | `completed_at`, `reopened_at` | the intent reopen |
| `shared_projection_acceptance` | SELECT | `acceptance_unit_id`, `scope_id`, `source_run_id`, `updated_at` | the accepted-unit join |
| `admin_replay_requests` | INSERT, SELECT, UPDATE | the [ledger rows](#shared-ledger-rows) | the key claim, duplicate read and finalize |

### Shared ledger rows

Replay and reopen both claim the body `idempotency_key` on
`admin_replay_requests`, so both manifests end with the same three rows:

| Privilege | Columns |
| --- | --- |
| INSERT | `created_at`, `idempotency_key`, `request_fingerprint`, `status` |
| SELECT | `idempotency_key`, `replayed_count`, `request_fingerprint`, `status`, `work_item_ids` |
| UPDATE | `completed_at`, `replayed_count`, `status`, `work_item_ids` |

`replayed_count`, `request_fingerprint` and `work_item_ids` are read only
when a key already exists (the duplicate read).

### Write triggers

Neither replay nor reopen needs a trigger row. The live proofs list every
UPDATE trigger on a table the manifest updates and every INSERT trigger on
a table it inserts into, and require each one to be named by a
`Grant.Trigger` row or to carry an exemption the catalog confirms:

| Trigger | Replay | Reopen | Why no row |
| --- | --- | --- | --- |
| `fact_work_items_container_image_identity_claim_epoch_advance` | columns | columns | `UPDATE OF last_attempt_at, container_image_identity_claim_epoch`, which neither manifest updates |
| `fact_work_items_cross_scope_completion` | when | when | needs `old.status` claimed or running |
| `fact_work_items_enforce_cross_scope_required_replay` | when | when | needs `old.status` claimed or running |
| `fact_work_items_enforce_provenance_edge_identity_upgrade` | when | when | needs `old.status` claimed or running |
| `fact_work_items_require_provenance_edge_identity_update` | fires | when | the body only sets `NEW.provenance_edge_identity_upgrade_required`; reopen's domains are outside its list |
| `ingestion_scopes_advisory_catalog_dirty_capture` | | columns | `UPDATE OF active_generation_id` (it also fires on INSERT and DELETE, which reopen never runs) |
| `ingestion_scopes_container_image_identity_state_reset` | | columns | `UPDATE OF active_generation_id` |
| `ingestion_scopes_winners_dirty_capture` | | columns | `UPDATE OF active_generation_id` |
| `scanner_advisory_scope_authority_epoch` | | definer | SECURITY DEFINER |

`when` and `fires` pin the exact `pg_get_triggerdef` text, and `fires`
also pins the SHA-256 of `prosrc` (`sha256`, not `md5`, which FIPS builds
reject). The replay seed proves the provenance trigger
fires on both provenance domains. `admin_replay_requests`,
`fact_replay_events` and `shared_projection_intents` have no write
triggers.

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
`AuditAppendGrants`, `CollectorFailureReadGrants` and `SchemaProbeGrants`
name. Regenerate it after a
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
  42501 and the handler answers 500. The retire changes no row and appends
  no audit event: core's admission pin lists a store failure as a silent
  path. The acknowledgement's durable state depends on the stage that
  failed, as the live proof checks:

  | Stage | Answer | Audit | Durable state |
  | --- | --- | --- | --- |
  | Resolve denied, or projection not current | 500 | `ack_failed` | nothing written, key unused |
  | Claim denied | 500 | none | nothing written |
  | Upsert denied | 500 | `ack_failed` | ledger row `in_progress`; a same-key retry answers 409 |
  | Finalize denied | 500 | none | acknowledgement committed, ledger row `in_progress` |
  | Duplicate load denied | first 200, same-key retry 500 | `ack_recorded` for the first | acknowledgement and completed ledger row |

  An older writer that changes an instance's configuration between the
  pre-claim resolve and the in-transaction resolve makes the second refuse:
  500 after the claim, key consumed. A not-current refusal on this route is
  visible as the 500, the `ack_failed` audit row, the span error and the
  coordinator's not-current gauge; no log line names the instance.
- The guard trigger's privilege need depends on the plan shape. A custom
  plan folds its registration subquery away; a generic plan keeps it. Under
  the default `plan_cache_mode=auto` PostgreSQL can move to a generic plan
  once statistics or repeated runs favor it (seen after an ANALYZE), so a
  role missing that row can work on a fresh database and fail later.
- The trigger function `mark_scanner_image_target_attempt` has no pinned
  search path, and every store statement names its tables unqualified. A
  writer or reader pool must keep `search_path` at `public`.
- Replay and reopen share `admin_replay_requests`. A key either one used
  answers 409 on the other, and ledger rows never expire.
- A misprovisioned replay role can fail after the requeue: a missing
  `fact_replay_events` grant answers 500 with the rows already pending, no
  event, and the key stuck `in_progress`, so a retry answers 409. A missing
  `fact_work_items` grant answers 500 with no row changed and the key also
  `in_progress`. A missing reopen grant rolls the reopen back and leaves
  the key `in_progress`. Run `ProbeSchema` at boot to catch these before
  the first request.
- The replay role can read `failure_message`, `failure_details` and
  `lease_owner` of every `fact_work_items` row, because core's RETURNING
  list (shared with dead-letter) names them. Narrowing that needs a core
  change.
- The reopen role can write `ingestion_scopes.ingested_at`; it needs that
  only for the fence's row lock. Such a write would also fire the
  SECURITY DEFINER `scanner_advisory_scope_authority_epoch` trigger.
- No replay or reopen manifest row depends on the plan mode; the proofs
  still run sufficiency in all three modes.
- No new metric, span, or log key. The retire counter
  `eshu_dp_workflow_unclaimed_retired_total`, the acknowledgement outcome
  counter, the reducer requeue counter `eshu_dp_reducer_requeue_total`
  (reasons `admin_replay`, `admin_reopen`) and their log lines come from
  core's stores; the replay handler's
  `eshu_dp_superseded_generation_fence_total` comes from the handler. All
  reach the host through `Deps.Instruments`.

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
