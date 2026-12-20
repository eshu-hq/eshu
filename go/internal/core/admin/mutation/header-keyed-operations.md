# Header-keyed admin mutations

Backfill, dead_letter, skip and reindex take an optional `Idempotency-Key`
header instead of a mandatory body `idempotency_key`. This file holds their
manifests, write-trigger notes, denied-stage outcomes and the residuals the
manifests carry. The package README covers the shared rules; every row
below is in schema `public`, every table row is column-level, and each unit
is measured necessary under `force_generic_plan` by the operation's live
proof and sufficient under `force_generic_plan`, `force_custom_plan` and
`auto`.

## The optional key

- A request with no `Idempotency-Key` header runs no ledger statement. A
  request with one claims it on `admin_replay_requests` before the mutation
  and finalizes it after. Dead_letter, skip and reindex hold the same three
  [ledger rows](README.md#shared-ledger-rows) as replay, reopen and
  recover_generations (including `UPDATE(created_at, reason_code)` for 1h
  claim-time CAS reclaim of stale `in_progress` rows, #11765); backfill holds
  the no-reclaim variant (same INSERT and SELECT, UPDATE omitting `created_at`
  and `reason_code`) because `RequestBackfillKeyed` never reclaims.
- The header must be one value of 1 to 255 visible ASCII bytes after
  trimming. Anything else answers 400 with a deny audit event
  (`<op>_refused_invalid_idempotency_key`), before any ledger or mutation
  statement.
- The fingerprint names the operation, so a key any other request used
  answers 409 with `<op>_idempotency_key_reused`. A key whose first request
  has not finalized answers 409 with no audit event while fresh (within 1h);
  after 1h a same-fingerprint retry reclaims it on dead_letter, skip and
  reindex (`<op>_idempotency_claim_reclaimed`), while backfill never reclaims.
- A mount neither requires nor strips the header. The host passes the
  request through as the client sent it.

Audit reason codes, all appended through the separate audit role:

| Operation | Allowed | Denied |
| --- | --- | --- |
| `backfill` | `backfill_accepted`, `backfill_idempotent_replay` | `backfill_refused_invalid_idempotency_key`, `backfill_idempotency_key_reused`, `backfill_refused_unknown_scope`, `backfill_refused_unknown_generation` |
| dead_letter | `dead_letter_accepted`, `dead_letter_idempotent_replay`, `dead_letter_idempotency_claim_reclaimed` | `dead_letter_refused_invalid_idempotency_key`, `dead_letter_idempotency_key_reused` |
| skip | `skip_accepted`, `skip_idempotent_replay`, `skip_idempotency_claim_reclaimed` | `skip_refused_invalid_idempotency_key`, `skip_idempotency_key_reused`, `skip_refused_ambiguous_scope` |
| reindex | `reindex_accepted`, `repository_reindex_accepted`, `reindex_idempotent_replay`, `reindex_idempotency_claim_reclaimed` | `reindex_refused_invalid_idempotency_key`, `reindex_idempotency_key_reused`, `repository_reindex_refused_unresolved_selectors` |

`dead_letter`, `skip`, `reindex`, and keyless `backfill` open no transaction;
keyed `backfill` wraps the ledger claim and backfill insert in one transaction
(`RequestBackfillKeyed`) so an unknown-selector `404` or insert failure rolls
the claim back atomically. None of the four takes `LOCK TABLE` or an advisory
lock. Dead-letter and skip take `FOR NO KEY UPDATE` row locks in
`work_item_id COLLATE "C"` order; the column UPDATE row satisfies them.

## backfill

POST `/api/v0/admin/backfill`, audits. 5 rows, 20 units.

| Object | Privilege | Columns | Needed by |
| --- | --- | --- | --- |
| schema `public` | USAGE | | every statement |
| `fact_backfill_requests` | INSERT | `backfill_request_id`, `created_at`, `generation_id`, `operator_note`, `scope_id` | the backfill insert (autocommit when keyless; in the claim transaction when keyed) |
| `admin_replay_requests` | INSERT, SELECT, UPDATE | the no-reclaim ledger rows (same INSERT and SELECT; UPDATE omits `created_at`, `reason_code`) | a keyed request |

The insert's foreign keys to `ingestion_scopes` and `scope_generations` need
no grant: PostgreSQL checks them as the table owner. Without a key, a re-run
records a second row, by core's decision; with a key, one row per key. The
insert calls no function and fires no trigger.

## dead_letter

POST `/api/v0/admin/dead-letter`, audits. 6 rows, 45 units.

| Object | Privilege | Columns | Needed by |
| --- | --- | --- | --- |
| schema `public` | USAGE | | every statement |
| `fact_work_items` | SELECT | `admission_wait_attempts`, `attempt_count`, `container_image_identity_v2_required`, `container_image_identity_v3_required`, `created_at`, `domain`, `failure_class`, `failure_details`, `failure_message`, `generation_id`, `lease_owner`, `replay_attempt_baseline`, `scope_id`, `stage`, `status`, `updated_at`, `visible_at`, `work_item_id` | the selection, the row lock, the SET expressions and the RETURNING list |
| `fact_work_items` | UPDATE | `claim_until`, `container_image_identity_v2_authorized_status`, `container_image_identity_v3_authorized_status`, `failure_class`, `failure_details`, `failure_message`, `lease_owner`, `status`, `updated_at`, `visible_at` | the update and its `FOR NO KEY UPDATE` lock |
| `admin_replay_requests` | INSERT, SELECT, UPDATE | the ledger rows | a keyed request |

The statement takes `dead_letter` and `failed` rows to `dead_letter`. A
claimed or succeeded row named by id is left alone. A second note on a
dead-lettered row folds the first under `prior_failure`.

## skip

POST `/api/v0/admin/skip`, audits. 8 rows, 50 units.

| Object | Privilege | Columns | Needed by |
| --- | --- | --- | --- |
| schema `public` | USAGE | | every statement |
| `ingestion_scopes` | SELECT | `active_generation_id`, `scope_id`, `source_key` | the selector resolve; `active_generation_id` only by a keyed request |
| `scope_generations` | SELECT | `generation_id`, `ingested_at`, `scope_id` | the active-generation read, keyed requests only |
| `fact_work_items` | SELECT | dead_letter's list without `admission_wait_attempts` (17 columns) | the selection, the row lock, the SET expressions and the RETURNING list |
| `fact_work_items` | UPDATE | the same 10 columns as dead_letter | the update and its `FOR NO KEY UPDATE` lock |
| `admin_replay_requests` | INSERT, SELECT, UPDATE | the ledger rows | a keyed request |

A keyed skip resolves the selector and its active generation before the
claim, so an ambiguous selector answers 409 with the key unconsumed. An
unknown or generation-less selector answers 200 with count 0, keyed or
not. The statement takes unleased `pending`, `retrying` and `failed` rows
to `dead_letter`; claimed, running, succeeded and dead-lettered rows are
left alone. The skip's and dead-letter's `fact_work_items` rows are
separate literals, because core's two statements can drift apart.

## reindex

POST `/api/v0/admin/reindex`, audits. 11 rows, 37 units. The handler uses
four ports over the one pool, as core wires them: the fleet reindexer, the
repository catalog matcher, the repository reindexer, and the admin store
for a keyed request.

| Object | Privilege | Columns | Needed by |
| --- | --- | --- | --- |
| schema `public` | USAGE | | every statement |
| `runtime_ingester_control` | INSERT | `ingester`, `reindex_request_requested_at`, `reindex_request_status`, `updated_at` | the fleet watermark upsert |
| `runtime_ingester_control` | SELECT | `ingester`, `reindex_request_requested_at` | the upsert's conflict target, `GREATEST` and RETURNING |
| `runtime_ingester_control` | UPDATE | `reindex_request_claimed_at`, `reindex_request_completed_at`, `reindex_request_error`, `reindex_request_requested_at`, `reindex_request_status`, `updated_at` | the upsert's `DO UPDATE` |
| `ingestion_scopes` | SELECT | `payload`, `scope_id`, `scope_kind` | the repository catalog match |
| `repository_reindex_requests` | INSERT, SELECT | `requested_at`, `scope_id` | the per-repository upsert |
| `repository_reindex_requests` | UPDATE | `requested_at` | the upsert's `DO UPDATE` |
| `admin_replay_requests` | INSERT, SELECT, UPDATE | the ledger rows | a keyed request |

A workspace request reaches `runtime_ingester_control` only; a repository
request reaches `ingestion_scopes` and `repository_reindex_requests` only.
Every repository selector must resolve to one git default-branch scope, or
the request answers 400, records nothing and leaves the key unconsumed.
The fleet watermark is one row per ingester and never moves backward. The
mount serves only the POST route, not the reindex progress read.

## Write triggers

The only write triggers on the tables these four write are the three UPDATE
triggers on `fact_work_items` (migration `529` dropped the retired `088` and
`096` rolling-upgrade triggers). `fact_backfill_requests`,
`runtime_ingester_control`, `repository_reindex_requests` and
`admin_replay_requests` have none, so backfill and reindex take an empty
exemption set. Dead-letter and skip share one set:

| Trigger | Exemption | Why no row |
| --- | --- | --- |
| `fact_work_items_cross_scope_completion` | when | needs `old.status` claimed or running |
| `fact_work_items_enforce_cross_scope_interest_unbounded` | when | needs `old.status` claimed or running |
| `fact_work_items_enforce_cross_scope_required_replay` | when | needs `old.status` claimed or running |

The skip seed holds pending and retrying reducer rows in
`container_image_identity` and `package_source_correlation`, so the proof
reaches the provenance domains; it needs no extra grant there.

## Denied-stage outcomes

What each live proof measures when one grant is missing:

| Missing | Answer | Ledger | Mutation | Audit |
| --- | --- | --- | --- | --- |
| the ledger rows, keyless request | success | no row | runs (backfill's row count is checked) | not asserted |
| the ledger rows, keyed request | 500 | no row | none | none |
| a mutation column, keyed | 500 | `in_progress`; a same-key retry is 409 (`dead_letter`, `skip`, `reindex`), or no row (`backfill` rolls back atomically) | none | none |
| unknown `scope_id` or `generation_id`, backfill | 404 | no row; same key may retry a valid scope | none | `backfill_refused_unknown_scope` or `backfill_refused_unknown_generation` |
| a finalize column, keyed | 500 | `in_progress`; a same-key retry is 409 | applied | none |
| skip's `scope_generations(ingested_at)` | keyless 200; keyed 500 | keyed: no row | keyless runs; keyed none | not asserted |

Eight concurrent posts of one key produce exactly one fresh answer; the
others are duplicates or 409.

## Residuals for the owner

Each is a consequence of core's unchanged SQL, and each unit is measured
necessary:

1. The dead_letter and skip roles read `failure_message`, `failure_details`
   and `lease_owner` of every `fact_work_items` row, and can update the ten
   listed columns, `status` included, on any row. Narrowing them needs a
   core change to the RETURNING and SET lists.
2. dead_letter reads `admission_wait_attempts` only because core's shared
   selection projects it.
3. The reindex role reads the whole `ingestion_scopes.payload` of every
   scope, of every kind, including any `remote_url` it holds. A separate
   catalog role or a core projection would remove that; both change `Deps`
   or core. The shipped variant uses one pool, as core wires it.
4. All four roles hold the ledger rows, so each can read every key's
   fingerprint and outcome and finalize any `in_progress` key. A host
   cannot drop them: the header is client-controlled.
5. Nothing in core reads `fact_backfill_requests` except the retirement
   census. Enabling the backfill route is a product decision.
6. Each operation has its own role. A shared dead_letter and skip role
   would give each the other's extra columns.
7. The four live proofs are enrolled like their siblings. The required
   `go-core` job runs all 15 mutation live proofs on every PR through
   `scripts/run-coreserve-live-consumer.sh`, and the scheduled
   `live-postgres-readiness` workflow still replays them from the
   `specs/live-tests.d` ledger.
