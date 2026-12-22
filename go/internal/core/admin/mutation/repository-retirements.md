# Repository retirements

`repository_retirements` (POST `/api/v0/admin/repository-retirements`,
audits) is the operator purge of eshu-hq/eshu-api#333. It is the one admin
mutation that deletes ingested data. This file holds its manifest, the
trigger and cascade notes, the denied-stage outcomes, the concurrency
outcomes, and the residuals the manifest carries. The package README covers
the shared rules. Every row is in schema `public`. Every SELECT, INSERT and
UPDATE row is column-level. All 201 units were measured necessary under
`force_generic_plan` through the mounted route. The whole manifest was
measured sufficient under `force_generic_plan`, `force_custom_plan` and
`auto`. Both measurements ran on PostgreSQL 18.7 in
`TestRepositoryRetirementsLeastPrivilegeLive`. The manifest needs PostgreSQL
18 or later; see Cascade.

## The request

The body names 1 to 25 repository selectors, a mandatory `reason` and a
mandatory `idempotency_key`. The handler resolves every selector before any
write; a selector that matches nothing, matches more than one repository,
or names a non-default-branch scope answers 400 and opens nothing. The route
then runs several transactions, each committed on its own:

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
3. **Purge.** One transaction per repository, in sorted `repo_id` order:
   - `FOR UPDATE` on the tombstone, then `FOR NO KEY UPDATE NOWAIT` on the
     scope rows (`scope_lock_busy` when a retention pass holds one);
   - the terminal gate;
   - the cascade pre-counts;
   - the two derive advisory locks under a bounded `lock_timeout`;
   - the keyed leftover deletes, the derived-fact pre-count and the key
     sidecar prunes;
   - the `ingestion_scopes` delete, which cascades, then the pass-state,
     consumption dirty-mark and relationship-generation deletes;
   - the tombstone completion with the `rows_deleted` ledger.

   At COMMIT the deferred constraint trigger
   `config_artifact_fence_pending_commit` runs.

The answer is 202 with one entry per repository (`completed`, or `blocked`
with `scope_lock_busy`, `derive_lock_busy` or `terminal_not_reached`). A
fence refusal (over budget, drain bound or lock budget spent) and a
different key against an open tombstone answer 409. Any other mark, fence
or purge error answers 500 with the per-repository entries (`failed`,
`refused` or `not_attempted`) and core's fixed detail.

Behind the mount, `RequireSharedPrincipal` admits only the shared mode with
all scopes, so the handler's own scope gate and its
`repository_retire_refused_unauthorized` audit reason cannot be reached.
Admission needs no SQL.

## Manifest

105 rows. The tombstone, scope and work rows:

| Object | Privilege | Columns | Needed by |
| --- | --- | --- | --- |
| schema `public` | USAGE | | every statement |
| `repository_retirements` | INSERT | `actor_class`, `actor_id_hash`, `generation_ids_hash`, `idempotency_key_hash`, `phase`, `reason_code`, `reason_hash`, `repo_id`, `requested_at`, `retirement_id`, `scope_id`, `scope_id_hash`, `state`, `updated_at` | the mark and the fence's marker insert |
| `repository_retirements` | SELECT | `fenced_at`, `graph_repo_root`, `graph_scope_ids`, `idempotency_key_hash`, `phase`, `readmitted_at`, `repo_id`, `retirement_id`, `rows_deleted`, `scope_id`, `state` | the mark's RETURNING and open-row read (key hash, partial-index predicate), the failed reset's predicate, the fence stamp's write-once reads, the purge claim, the completion's predicate and ledger merge |
| `repository_retirements` | UPDATE | `blocked_reason`, `claim_until`, `failure_class`, `failure_details`, `fenced_at`, `graph_repo_root`, `graph_scope_ids`, `lease_owner`, `next_attempt_at`, `phase`, `retired_at`, `rows_deleted`, `state`, `updated_at` | the claim's `FOR UPDATE`, the completion; the same-key failed reset (issued on every resume, matching only a `failed` row, so its columns stay necessary on the fence path) and the fence's `fenced_at`/graph-capture stamp (#10822 S1) |
| `ingestion_scopes` | SELECT | `active_generation_id`, `observed_at`, `partition_key`, `payload`, `scope_id`, `scope_kind` | the catalog match (the whole payload), the fence and purge scope resolves, the in-fence capture's active-generation root read (#10822 S1) |
| `ingestion_scopes` | UPDATE | `active_generation_id` | the active-pointer null and both scope row locks |
| `ingestion_scopes` | DELETE (table) | | the scope delete |
| `scope_generations` | SELECT | `generation_id`, `scope_id`, `status` | prechecks, the generation pairs, the assertion, the terminal gate, the generation list |
| `scope_generations` | UPDATE | `status`, `superseded_at` | the supersede |
| `fact_work_items` | SELECT | `claim_until`, `failure_class`, `failure_details`, `failure_message`, `generation_id`, `scope_id`, `stage`, `status`, `updated_at`, `work_item_id` | the precheck, drain, row-lock fence, recheck, marks (prior-failure fold) and assertion |
| `fact_work_items` | UPDATE | `claim_until`, `failure_class`, `failure_details`, `lease_owner`, `status`, `updated_at` | the row-lock fence (`FOR NO KEY UPDATE`) and the projector and reducer marks |
| `fact_records` | SELECT | `fact_id`, `fact_kind`, `generation_id`, `is_tombstone`, `observed_at`, `payload`, `scope_id`, `source_system` | the in-fence capture's repository-fact root read (#10822 S1) and the purge's derived-fact pre-count (`scope_id`) |

The purge's cascade pre-counts read `scope_id` of `tenant_scope_grants`,
`tenant_repository_grants`, `identity_role_scope_targets` and
`identity_role_repository_targets`, `generation_id` of
`service_evidence_snapshots`, and `scope_id` of `fact_records` (the derived
scope's facts). Each of the 38 keyed deletes holds SELECT on the columns its
WHERE clause reads and a table-level DELETE:

| Predicate columns | Tables |
| --- | --- |
| `repo_id` | `content_files`, `content_entities`, `content_file_references`, `repository_refs`, `repository_content_coverage_summaries`, `code_function_fingerprint`, `code_fingerprint_band`, `content_file_ref_deltas`, `content_file_ref_delta_bases`, `infra_resource_entities`, `config_artifact_paths` |
| `repo` | `function_summaries`, `function_sources`, `function_graph_ids` |
| `scope_id` | `repository_reindex_requests`, `repository_selection_observations`, `collector_generation_dead_letters`, `supply_chain_impact_write_admission`, `reducer_readiness_waits`, `reducer_waiting_items`, `supply_chain_impact_scope_pass_state`, `package_manifest_consumption_key_dirty_scopes` |
| `asset_scope_id` | `supply_chain_impact_asset_dirty_triggers` |
| `repository_id`, `scope_id` | `shared_projection_intents`, `shared_projection_unroutable_intents` |
| `decision_id` (and `repository_id`) | `projection_decision_evidence`, `projection_decisions` |
| `xrd_scope_id` / `target_scope_id` | `crossplane_satisfied_by_redrive_state`, `crossplane_satisfied_by_redrive_target_ledger` |
| `generation_id` (and `scope_id`) | `relationship_evidence_facts`, `relationship_candidates`, `service_materialization_generations` |
| `generation_id`, `scope_id` | the four key sidecars `relationship_reference_candidate_keys`, `package_manifest_consumption_keys`, `package_registry_identity_keys`, `security_alert_reconciliation_keys` |
| `generation_id`, `scope` | `relationship_generations` |

`infra_resource_entity_dirty_repos` is deleted by `repo_id` too; its SELECT
row also carries `marked_at` for the trigger below. With the scope and
fence-pending rows, the manifest holds 40 table-level DELETE rows. A
hermetic test pins exactly those 40 tables.

No ledger row: the handler holds no admin store. The tombstone is the
idempotency record, and the body key is mandatory. No row grants DELETE on
`repository_retirements`.

## Triggers

Four SECURITY INVOKER triggers run as the role, so their bodies add rows
named by `Grant.Trigger`:

| Trigger | Fired by | Rows |
| --- | --- | --- |
| `ingestion_scopes_container_image_identity_state_reset` | the fence's active-pointer null | `container_image_identity_scope_state` INSERT (`activation_epoch`, `active_generation_id`, `scope_id`), SELECT (the same), UPDATE (`activation_epoch`, `active_generation_id`, `active_set_id`, `fencing_token`, `published_claim_epoch`, `source_fact_key`, `updated_at`); USAGE on sequence `container_image_identity_activation_epoch_seq` |
| `content_entities_infra_dirty_delete` | the purge's `content_entities` delete of an infra entity type | `infra_resource_entity_dirty_repos` INSERT (`marked_at`, `repo_id`), UPDATE (`marked_at`) |
| `content_files_version_fence_delete` | the purge's `content_files` delete; statement-level, so it fires even for zero rows | `config_artifact_fence_pending` INSERT (`bumped_xid`, `repo_id`) |
| `config_artifact_fence_pending_commit` | the purge COMMIT, after a staged row | `config_artifact_fence_pending` SELECT (`bumped_xid`, `repo_id`) and DELETE; `config_artifact_content_versions` INSERT, SELECT (`bumped_at`, `bumped_xid`, `repo_id`, `version`), UPDATE (`bumped_at`, `bumped_xid`, `version`) |

The sequence row is the reason `ObjectSequence` exists: the reset body calls
`nextval`, which needs sequence USAGE, and no table or schema row can
express it. Measured without it, the fence fails with `permission denied for
sequence container_image_identity_activation_epoch_seq`. A missing commit
trigger row fails the purge's COMMIT statement itself.

The trigger-accounting test exempts the rest against the catalog:

- `fact_work_items_cross_scope_completion`,
  `fact_work_items_enforce_cross_scope_interest_unbounded`, and
  `fact_work_items_enforce_cross_scope_required_replay` are `when`
  exemptions with pinned text. The fence's new status is always
  `superseded`, and every clause needs another new status (migration `529`
  dropped the retired `088` and `096` triggers on `fact_work_items`).
- `ingestion_scopes_advisory_catalog_dirty_capture`,
  `ingestion_scopes_changed_since_cleanup`,
  `ingestion_scopes_winners_dirty_capture`,
  `ingestion_scopes_winners_dirty_capture_delete`,
  `scanner_advisory_scope_authority_epoch` and
  `scope_generations_advisory_catalog_dirty_capture` are SECURITY DEFINER.

### Cascade

The `ingestion_scopes` delete cascades into 146 tables, 65 of them
`eshu_search_index_terms` partitions. With the other DELETE rows, the closure
reaches 148 tables of the 352 in `public`. The cascade itself needs no grant:
PostgreSQL runs a referential action as the child table's owner. The census
pins the user DELETE triggers on cascaded children to five (inherited
partition-leaf trigger copies excluded via `tgparentid = 0` so leaf-only
triggers remain pinned, and the 524 cutover dropped the 517b delta capture
trigger):

- `fact_records.package_manifest_consumption_keys_dirty_delete` (invoker);
- `graph_projection_phase_state.graph_projection_phase_state_domain_readiness_delete`
  (definer);
- `scope_generations.scope_generations_advisory_catalog_dirty_capture`
  (definer);
- `scope_generations.scope_generations_retention_row_count_cache_cleanup`
  (definer);
- `tenant_scope_grants.scanner_scope_grant_authority_epoch` (definer).

It also pins the one SET NULL child, `fact_backfill_requests`, to no UPDATE
trigger. The four definer triggers run as their function owner on every
version. The invoker trigger, added by migration 143, inserts into
`package_manifest_consumption_key_dirty_scopes`. Whose privileges it uses
depends on the server version:

- **PostgreSQL 18 and later.** AFTER triggers fire as the role that was active
  when the trigger event was queued, here the owner running the cascade (the
  PostgreSQL 18 release note "Execute AFTER triggers as the role that was
  active when trigger events were queued"). The manifest holds no row for it.
  It is measured through the route: the role holds no INSERT on
  `package_manifest_consumption_key_dirty_scopes`, yet the cascade marks both
  scopes and the purge's later delete reports 2 in the ledger. A direct
  `DELETE FROM fact_records` as the role is denied.
- **PostgreSQL 17 and earlier.** The queued trigger fires after the
  referential action has restored the session role, so it runs as the
  calling role. A disposable PostgreSQL 17.12 with a model of the same shape
  (parent to child `ON DELETE CASCADE`, an invoker AFTER DELETE row trigger
  on the child running `INSERT ... ON CONFLICT (scope_id) DO UPDATE SET
  marked_at = EXCLUDED.marked_at`, a role holding only SELECT and DELETE on
  the parent) failed the cascade DELETE with `permission denied for table`
  on the marks table; the same script succeeded on 18.7. It took INSERT
  (`scope_id`), UPDATE (`marked_at`), SELECT (`scope_id`) and SELECT
  (`marked_at`) on the marks table to pass on 17.12. The manifest already
  holds SELECT (`scope_id`) there, so the pre-18 addition is INSERT
  (`scope_id`), UPDATE (`marked_at`) and SELECT (`marked_at`). That set is
  measured on the model only, not on the production schema.

No row is added for the pre-18 case: under `force_generic_plan` it would be
unnecessary on 18, and the necessity test would rightly fail. Core declares
no PostgreSQL floor of its own. Every CI lane, the Compose tag and the
deployment docs use PostgreSQL 18, and the only enforced floor is 18.7 for
reader snapshot export. `ProbeSchema` cannot see the pre-18 gap, because no
manifest row covers it. The live cascade census fails below
`server_version_num` 180000 instead of reporting the gap as a missing grant.

### Locks and settings

- The fence locks target `fact_work_items` rows with ordered `FOR NO KEY UPDATE`
  row locks (#12919), which use the existing column `SELECT` and `UPDATE`
  privileges. No table-level `DELETE` or `LOCK TABLE` privilege on
  `fact_work_items` is needed or granted.
- The advisory locks (`pg_advisory_xact_lock` and the try form) and
  `set_config` of `lock_timeout` and `eshu.purge_prior_lock_timeout` need no
  grant; measured as a role holding only schema USAGE.

## Denied stages

One representative denial per stage, measured over HTTP with a separate
audit role, followed by a correctly provisioned re-post of the same key:

| Stage | Unit removed | Answer | Audit | Durable state | Same-key re-post |
| --- | --- | --- | --- | --- | --- |
| catalog | SELECT `ingestion_scopes(payload)` | 500 | none | nothing | 202 `completed`, `duplicate: false` |
| mark | INSERT `repository_retirements(reason_hash)` | 500 | none | nothing | 202 `completed`, `duplicate: false` |
| fence | USAGE on the sequence | 500 | `repository_retire_accepted`, `repository_retire_refused` | tombstone `pending/fenced`, no generation superseded | 202 `completed`, `duplicate: true` |
| purge statement | DELETE `content_files` | 500 | `repository_retire_accepted`, `repository_retire_failed` | tombstone `pending/fenced`, generations superseded, rows present | 202 `completed`, `duplicate: true` |
| purge commit | INSERT `config_artifact_content_versions(version)` | 500 | `repository_retire_accepted`, `repository_retire_failed` | as above | 202 `completed`, `duplicate: true` |

While the fence-stage tombstone is open, a different key answers 409 with
`repository_retire_refused`. The re-post appends
`repository_retire_accepted` and `repository_retire_completed`. Across the
201 necessity units: 23 deny at the catalog or mark, 65 at the fence, 113 at
the purge. Since #7766 the mark needs no UPDATE on a fresh insert and reads `idempotency_key_hash`
and `readmitted_at` only on a resume; since #10822 S1 every resume also issues
the failed reset (zero rows on a non-failed row) and every fence issues the
capture reads and the `fenced_at` stamp, so all of those units deny at the
fence (the marker resumes the row; the capture also moved the `fact_records`
scope and state reads from purge-stage to fence-stage denials), including
UPDATE (`updated_at`), which the reset and stamp now write at the fence.
Each answers 500 with 42501 recorded (or 42P01 for the schema
unit) and leaves no complete tombstone and no purged row.

A successful request appends `repository_retire_accepted` and
`repository_retire_completed` per repository and moves
`eshu_dp_repository_retirements_total` with outcomes `accepted` and
`completed`. A same-key re-post after completion answers 400 "no repository
matched" and opens nothing.

## Concurrency

Six concurrent posts of one key. The reply mix varies. Five repeats on
PostgreSQL 18.7 gave: 1 `completed` and 5 `blocked` with `scope_lock_busy`
(three runs); 1 `completed`, 4 `blocked` and one 500 (one run); and 3
`completed` with three 500s (one run). The proof asserts invariants, not the
counts: every 202 is `completed` or `blocked` with `scope_lock_busy` (any
other blocked reason fails), at least one completes, there is one
tombstone, no 40P01 and no 42501, and the ledger counts the two scopes once.
Two more classes are legitimate. A request whose catalog match follows the
purge commit answers 400. A request whose catalog match precedes another
request's purge commit, but whose fence follows it, finds no lockable scope
and answers 500 `refused`; that is read from core's fence source (the
marker-scope check in `fenceAcquire`). The 500s in the repeats were counted
by status only, so which class they were is not recorded.

Lock order on the route: advisory repository keys (sorted), then scope rows
(sorted), then target `fact_work_items` rows (`ORDER BY work_item_id COLLATE
"C" FOR NO KEY UPDATE`), inside the fence. In each
purge the order is the tombstone row, the scope rows with NOWAIT, then the
derive advisory locks, then the deletes in core's documented writer order.
`scope_lock_busy` and `derive_lock_busy` are core's designed exits, never
retried here.

## Residuals for the owner

Enabling this lane is the purge-authority owner decision (eshu-api
README, Owner decisions 3). This is the strictest variant measured. A holder
of the role can:

1. Delete any row, unfiltered, of the 40 DELETE tables. The
   `ingestion_scopes` DELETE alone cascades into 111 tables. Together the
   DELETE rows reach 123 cascaded tables of the 321 in `public`:
   the whole ingested corpus.
2. Take any lock mode up to ACCESS EXCLUSIVE on those 40 tables. The route
   itself takes no table-level `EXCLUSIVE` lock on `fact_work_items`: it
   fences only the retiring scopes' non-terminal work rows with `FOR NO KEY
   UPDATE`, so unrelated scopes continue claiming freely.
3. Take advisory locks. PostgreSQL has no grant for them, so they cannot be
   scoped to this role.
4. Burn container image identity activation epochs (sequence USAGE allows
   `nextval`, never `setval`).
5. Null any scope's active pointer, supersede any generation or work item,
   and open a tombstone that blocks a repository's ingest.
6. Read `ingestion_scopes.payload` of every scope, `failure_message` and
   `failure_details` of every `fact_work_items` row, and (since #10822 S1)
   `payload` of every `fact_records` row. The fence's marks fold the prior
   failure text and the in-fence capture reads the repository facts' paths;
   all are measured necessary. The fact payload widening is the S1 capture's
   cost: column privileges cannot scope the read to `repository` facts of
   the retiring scopes. Review trigger (`#10822` S3): when the graph
   retraction phase lands, re-scope `fact_records(payload)` behind a narrow
   covering view (or `SECURITY DEFINER` capture helper) restricted to
   `fact_kind = 'repository'` rows of retiring scopes.
7. Leave an open `pending/fenced` tombstone behind: any missing fence or
   purge grant does this, and core's commit gate treats the repository as
   retiring until a correctly provisioned same-key re-post completes it.
   `ProbeSchema` at boot, which sees the sequence row, is the guard for a
   missing grant, not for item 8.
8. Fail on PostgreSQL 17 or earlier with no probe finding: the cascade's
   `fact_records` invoker trigger then needs rows the manifest omits (see
   Cascade), and the route fails at the purge's `ingestion_scopes` delete.
   The mark and fence have committed by then, so an open tombstone remains.
   The choice between a PostgreSQL 18 floor for this manifest and a second
   manifest with the pre-18 rows is an owner decision. Until it is made the
   floor is a deployment fact, not a probed one. A cheap guard is a
   `server_version_num >= 180000` check by the satellite host before it
   mounts the route. Putting it in `ProbeSchema` needs a per-manifest floor
   in the probe input and a new finding kind, which would change the
   report for every manifest, so it is recommended as a follow-up and not
   done here.

The role cannot run DDL or TRUNCATE, delete or readmit a tombstone, touch
audit rows, write cascaded tables directly, delete or table-lock
`fact_work_items`, move the sequence with `setval`, or read content payloads.

No metric is added. Only `eshu_dp_repository_retirements_total` reaches the
host: core builds the purger without instruments, so the purged and
derived-scope counters stay silent on this route.
