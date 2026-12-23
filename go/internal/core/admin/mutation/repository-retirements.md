# Repository retirements

`repository_retirements` (POST `/api/v0/admin/repository-retirements`,
audits) is the operator retirement handoff of eshu-hq/eshu-api#333. Since
the #10822 S5 cutover the API only marks and fences; the reducer-hosted
retirement runner claims the fenced tombstone and finishes graph
retraction, census, and purge under its own privileges. This file holds
the API manifest, trigger notes, denied-stage outcomes, concurrency
outcomes, and residuals. The package README covers the shared rules.
Every row is in schema `public`. Every SELECT, INSERT and UPDATE row is
column-level. All 88 units were measured necessary under
`force_generic_plan` through the mounted route. The whole manifest was
measured sufficient under `force_generic_plan`, `force_custom_plan` and
`auto`. Both measurements ran on PostgreSQL 18.7 in
`TestRepositoryRetirementsLeastPrivilegeLive`.

## The request

The body names 1 to 25 repository selectors, a mandatory `reason` and a
mandatory `idempotency_key`. The handler resolves every selector before any
write; a selector that matches nothing, matches more than one repository,
or names a non-default-branch scope answers 400 and opens nothing. The route
then runs two steps, each committed on its own:

1. **Mark.** One autocommit `INSERT ... ON CONFLICT DO NOTHING` per
   repository opens a `pending/fenced` tombstone in `repository_retirements`.
   The insert names no conflict target, so both unique open-row indexes
   (`repo_id`, and `repo_id` plus `idempotency_key_hash`) arbitrate and a
   concurrent loser never raises 23505 (#7766). When it inserts nothing, a
   second statement reads the open row: the same key resumes it
   (`duplicate: true` in the answer; a same-key `failed` row first resets
   to `pending` in the same resume, #10822 S1), a different key answers 409, and no
   open row (it closed in between, or the retirement id collided) answers
   500 with nothing written, so a re-post resolves it.
2. **Fence.** First a drain: reads with no lock held until no projector or
   reducer lease is live. Then one transaction:
   - `lock_timeout` set with `set_config`;
   - the per-repository exclusive advisory keys, in sorted order;
   - `FOR NO KEY UPDATE` on the scope rows, ordered by `scope_id`;
   - the under-lock budget recheck;
   - a 1 s ordered `FOR NO KEY UPDATE` row-lock fence on the target scopes'
     non-terminal `fact_work_items` rows (`ORDER BY work_item_id COLLATE "C"`),
     then the live-lease recheck;
   - the marks: supersede the live generations, null each scope's
     `active_generation_id`, supersede the projector and reducer rows (with
     their prior failure folded into `failure_details`), and delete the
     reindex requests;
   - the in-fence graph capture (#10822 S1): under the scope row locks and
     before the active-pointer null, each repository's scope ids and repo
     root derive from the active generations' repository facts (fact path,
     else local_path, else the scope payload's repo_path);
   - the tombstone mark again (the same insert and read, in the fence
     transaction), then the `fenced_at` and write-once graph-capture stamp
     on each marker, then the assertion.

   A lock timeout, deadlock (`40P01`), or phantom pending reducer row at the
   step-8 assertion restarts the fence inside core's deadline.

The answer is 202 with one `retiring` entry per repository. The tombstone
stays `pending/fenced` with `fenced_at` set, `ingestion_scopes` rows intact
with `active_generation_id` NULL, generations and work items superseded,
and `graph_scope_ids` captured; nothing is purged by the API. A fence
refusal (over budget, drain bound or lock budget spent) and a different key
against an open tombstone answer 409. Any other mark or fence error answers
500 with the per-repository entries (`failed`, `refused` or `not_attempted`)
and core's fixed detail.

Behind the mount, `RequireSharedPrincipal` admits only the shared mode with
all scopes, so the handler's own scope gate and its
`repository_retire_refused_unauthorized` audit reason cannot be reached.
Admission needs no SQL.

## Manifest

17 rows. The tombstone, scope and work rows:

| Object | Privilege | Columns | Needed by |
| --- | --- | --- | --- |
| schema `public` | USAGE | | every statement |
| `repository_retirements` | INSERT | `actor_class`, `actor_id_hash`, `generation_ids_hash`, `idempotency_key_hash`, `phase`, `reason_code`, `reason_hash`, `repo_id`, `requested_at`, `retirement_id`, `scope_id`, `scope_id_hash`, `state`, `updated_at` | the mark and the fence's marker insert |
| `repository_retirements` | SELECT | `fenced_at`, `graph_repo_root`, `graph_scope_ids`, `idempotency_key_hash`, `phase`, `readmitted_at`, `repo_id`, `retirement_id`, `scope_id`, `state` | the mark's RETURNING and open-row read (key hash, partial-index predicate), the failed reset's predicate, the fence stamp's write-once reads |
| `repository_retirements` | UPDATE | `blocked_reason`, `claim_until`, `failure_class`, `failure_details`, `fenced_at`, `graph_repo_root`, `graph_scope_ids`, `lease_owner`, `next_attempt_at`, `state`, `updated_at` | the same-key failed reset (issued on every resume, matching only a `failed` row, so its columns stay necessary on the fence path) and the fence's `fenced_at`/graph-capture stamp (#10822 S1) |
| `ingestion_scopes` | SELECT | `active_generation_id`, `observed_at`, `partition_key`, `payload`, `scope_id`, `scope_kind` | the catalog match (the whole payload), the fence scope resolve, the in-fence capture's active-generation root read (#10822 S1) |
| `ingestion_scopes` | UPDATE | `active_generation_id` | the active-pointer null and the scope row locks |
| `repository_reindex_requests` | SELECT | `scope_id` | the fence reindex delete predicate |
| `repository_reindex_requests` | DELETE (table) | | the fence reindex delete |
| `scope_generations` | SELECT | `generation_id`, `scope_id`, `status` | prechecks, the generation pairs, the assertion |
| `scope_generations` | UPDATE | `status`, `superseded_at` | the supersede |
| `fact_work_items` | SELECT | `claim_until`, `failure_class`, `failure_details`, `failure_message`, `generation_id`, `scope_id`, `stage`, `status`, `updated_at`, `work_item_id` | the precheck, drain, row-lock fence, recheck, marks (prior-failure fold) and assertion |
| `fact_work_items` | UPDATE | `claim_until`, `failure_class`, `failure_details`, `lease_owner`, `status`, `updated_at` | the row-lock fence (`FOR NO KEY UPDATE`) and the projector and reducer marks |
| `fact_records` | SELECT | `fact_id`, `fact_kind`, `generation_id`, `is_tombstone`, `observed_at`, `payload`, `scope_id`, `source_system` | the in-fence capture's repository-fact root read (#10822 S1) |

Plus the fence trigger rows below. A hermetic test pins exactly the one
DELETE table.

No ledger row: the handler holds no admin store. The tombstone is the
idempotency record, and the body key is mandatory. No row grants DELETE on
`repository_retirements`.

## Triggers

One SECURITY INVOKER trigger runs as the role, so its body adds rows named
by `Grant.Trigger`:

| Trigger | Fired by | Rows |
| --- | --- | --- |
| `ingestion_scopes_container_image_identity_state_reset` | the fence's active-pointer null | `container_image_identity_scope_state` INSERT (`activation_epoch`, `active_generation_id`, `scope_id`), SELECT (the same), UPDATE (`activation_epoch`, `active_generation_id`, `active_set_id`, `fencing_token`, `published_claim_epoch`, `source_fact_key`, `updated_at`); USAGE on sequence `container_image_identity_activation_epoch_seq` |

The sequence row is the reason `ObjectSequence` exists: the reset body calls
`nextval`, which needs sequence USAGE, and no table or schema row can
express it. Measured without it, the fence fails with `permission denied for
sequence container_image_identity_activation_epoch_seq`.

The trigger-accounting test exempts the rest against the catalog:

- `fact_work_items_cross_scope_completion`,
  `fact_work_items_enforce_cross_scope_interest_unbounded`, and
  `fact_work_items_enforce_cross_scope_required_replay` are `when`
  exemptions with pinned text. The fence's new status is always
  `superseded`, and every clause needs another new status (migration `529`
  dropped the retired `088` and `096` triggers on `fact_work_items`).
- `ingestion_scopes_advisory_catalog_dirty_capture`,
  `ingestion_scopes_winners_dirty_capture`,
  `scanner_advisory_scope_authority_epoch` and
  `scope_generations_advisory_catalog_dirty_capture` are SECURITY DEFINER.

### Locks and settings

- The fence locks target `fact_work_items` rows with ordered `FOR NO KEY UPDATE`
  row locks (#12919), which use the existing column `SELECT` and `UPDATE`
  privileges. No table-level `DELETE` or `LOCK TABLE` privilege on
  `fact_work_items` is needed or granted.
- The advisory locks (`pg_advisory_xact_lock` and the try form) and
  `set_config` of `lock_timeout` need no grant; measured as a role holding
  only schema USAGE.

## Denied stages

One representative denial per stage, measured over HTTP with a separate
audit role, followed by a correctly provisioned re-post of the same key:

| Stage | Unit removed | Answer | Audit | Durable state | Same-key re-post |
| --- | --- | --- | --- | --- | --- |
| catalog | SELECT `ingestion_scopes(payload)` | 500 | none | nothing | 202 `retiring`, `duplicate: false` |
| mark | INSERT `repository_retirements(reason_hash)` | 500 | none | nothing | 202 `retiring`, `duplicate: false` |
| fence | USAGE on the sequence | 500 | `repository_retire_accepted`, `repository_retire_refused` | tombstone `pending/fenced`, no generation superseded | 202 `retiring`, `duplicate: true` |

While the fence-stage tombstone is open, a different key answers 409 with
`repository_retire_refused`. The re-post appends
`repository_retire_accepted` and `repository_retire_retiring`. Each necessity
unit answers 500 with 42501 recorded (or 42P01 for the schema unit) and
leaves no purged row.

A successful request appends `repository_retire_accepted` and
`repository_retire_retiring` per repository and moves
`eshu_dp_repository_retirements_total` with outcomes `accepted` and
`retiring`. A same-key re-post after the handoff resumes the open row and
answers 202 `retiring` with `duplicate: true`.

## Concurrency

Six concurrent posts of one key converge to one open `pending/fenced`
tombstone with nothing purged: every 202 is `retiring`, at least one post
reaches `retiring`, there is no 40P01 and no 42501, and a final same-key
re-post answers 202 `retiring`.

Lock order on the route: advisory repository keys (sorted), then scope rows
(sorted), then target `fact_work_items` rows (`ORDER BY work_item_id COLLATE
"C" FOR NO KEY UPDATE`), inside the fence.

## Residuals for the owner

Enabling this lane is the owner decision (eshu-api README, Owner decisions
3). This is the strictest variant measured. A holder of the role can:

1. Delete any row, unfiltered, of `repository_reindex_requests` (the one
   DELETE row) and take any lock mode up to ACCESS EXCLUSIVE on it. The
   route itself fences only the retiring scopes' non-terminal work rows
   with `FOR NO KEY UPDATE`, so unrelated scopes continue claiming freely.
2. Take advisory locks. PostgreSQL has no grant for them, so they cannot be
   scoped to this role.
3. Burn container image identity activation epochs (sequence USAGE allows
   `nextval`, never `setval`).
4. Null any scope's active pointer, supersede any generation or work item,
   and open a tombstone that blocks a repository's ingest.
5. Read `ingestion_scopes.payload` of every scope, `failure_message` and
   `failure_details` of every `fact_work_items` row, and (since #10822 S1)
   `payload` of every `fact_records` row. The fence's marks fold the prior
   failure text and the in-fence capture reads the repository facts' paths;
   all are measured necessary. Review trigger (`#10822` S3): re-scope
   `fact_records(payload)` behind a narrow covering view (or
   `SECURITY DEFINER` capture helper) restricted to `fact_kind =
   'repository'` rows of retiring scopes.
6. Leave an open `pending/fenced` tombstone behind: any missing fence grant
   does this, and core's commit gate treats the repository as retiring
   until a correctly provisioned same-key re-post fences it. `ProbeSchema`
   at boot, which sees the sequence row, is the guard for a missing grant.

The role cannot run DDL or TRUNCATE, delete or readmit a tombstone, delete
`ingestion_scopes` or `content_files`, touch audit rows, delete or
table-lock `fact_work_items`, move the sequence with `setval`, or read
content payloads.

No metric is added. Only `eshu_dp_repository_retirements_total` reaches the
host from this route; the runner's purge counters are the reducer's.
