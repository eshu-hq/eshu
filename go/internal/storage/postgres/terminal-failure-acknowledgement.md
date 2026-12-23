# Collector terminal failure acknowledgement (#8830)

`TerminalFailureAckStore` (`collector_terminal_failure_ack.go`) records an
operator acknowledgement of a collector terminal failure in
`collector_terminal_failure_acknowledgements` (migration 231), primary key
`(collector_kind, collector_instance_id, scope_id)`, no foreign key. The status
read `workflowCollectorTerminalFailuresQuery`
(`workflow_terminal_failure_status.go`) joins the rows back so an acknowledged
failure is returned as acknowledged instead of degrading the instance.

## Write

`ResolveTarget` reads the instance (kind match, enabled, not deactivated) and the
newest unresolved `failed_terminal` row on the scope inside the instance's window
(3 x `scan_interval`, 30 minute floor). `Acknowledge` repeats that read inside one
READ COMMITTED transaction and upserts the row it saw: `failure_at` is that row's
`updated_at`, `work_item_id` its id, and `failure_class` its raw class. It
refuses an inactive or mismatched instance, a scope with no unresolved failure
inside the window, and (when the caller names one) a bounded class that differs.
The write touches only the acknowledgement row, so it shares no lock with the
failure writers, which update claimed work items. The caller's idempotency
ledger (`admin_replay_requests`) serializes retries; two different keys both
commit and the later row stands.

`ListTerminalFailureAcks` is the admin read and the only one that returns the
reason.

## One covering rule

`workflowTerminalFailureAckCovers` is the only definition of when an
acknowledgement `k` covers a `failed_terminal` row `t` of the same target: `t` is
not later than `k.failure_at`, or `t` has the raw class `k.failure_class` (NULL
and empty agree) and no completed row of the target landed between
`k.failure_at` and `t.updated_at`. Both laterals of the status read use it. It
reads only `updated_at` values written by one clock family, never `now()`. Never
copy it into another query.

The acknowledgement stores the failure it saw, not a reference to the work item,
so workflow work-item retention (#8829) can delete the failed row without
touching it. There is no expiry and no sweeper.

## List

`ListTerminalFailures` (`collector_terminal_failure_list.go`) is the discovery read
behind `POST /api/v0/admin/collector-failures/query`: for one instance it lists the
newest unresolved failure per (scope, acknowledged) inside the instance's window,
paged by scope id. It is the status read unrolled per scope and shares its window,
`workflowTerminalFailureResolvedBy`, and `workflowTerminalFailureAckCovers`, so its
unacknowledged items are what the status read's `u` lateral considers and its
acknowledged items what the `a` lateral considers. Its completed probe adds a window
bound (`s.updated_at >= cutoff`) of its own; without it the planner hashes every
completed row of the instance (35 ms against 0.3 ms at 115,200 completed rows).

## Status read

The `u` lateral returns the newest unresolved failure no acknowledgement covers.
A scope pre-filter (`t.scope_id <> ALL(acknowledged scopes of the instance)`)
keeps a row on an unacknowledged scope from probing the acknowledgement table and
keeps the planner from running the completed probe on a covered row first. The
`a` lateral returns the newest covered failure and sits behind a One-Time Filter
for an instance with no acknowledgement. Both keep the
`workflow_work_items_failed_terminal_instance_updated_idx` seek in index order
with no Sort.

Plan and cost: (#8830).

## Satellite reader without configuration

This section is the #11715 contract. `collector_instances.configuration` is free JSONB and can hold secret material,
so a reader outside core, such as the eshu-api admin collector-failure list, must
not be granted it. That reader needs two values derived from it: whether the
instance is extension-hosted, and its scan interval. Migration 367 stores both
as typed columns, plus a generated `projection_current` flag:

| Column | Meaning |
| --- | --- |
| `extension_hosted` | `activation.IsConfiguration` of the stored configuration text. |
| `scan_interval_ns` | `scan_interval` in nanoseconds when set and readable; NULL when unset or unreadable, which the window treats as zero. |
| `projection_version` | Derivation version, `CollectorInstanceProjectionVersion` (1). |
| `projection_source_sha256` | SHA-256 of the configuration text the derivation ran on. Never granted. |
| `projection_current` | TRUE only when the digest matches the stored configuration and the version is 1. |

`ReconcileCollectorInstances` reads the jsonb-canonical text of each desired
configuration in one statement before its transaction, derives the projection
with `deriveCollectorInstanceProjection` (the same helper
`listCoordinatorCollectorInstances` uses), and writes both in the same upsert.
The raw document is never the input: duplicate or case-variant keys make the raw
and stored texts derive differently. After each successful reconcile the
coordinator runs `RepairCollectorInstanceProjections`, a keyset sweep of every
row that is not current, disabled and deactivated rows included. Each row is one
autocommit compare-and-set that matches only while the stored configuration
still hashes to the digest it derived from. A writer without the projection (an
older coordinator, a direct INSERT) leaves the row not current until the sweep
repairs it.

On an instance adopted by the public-advisory policy, the migration 254 row
fence drops any write by a role that does not own
`scanner_advisory_owned_instances`. Every contracted coordinator is such a role,
so neither its upsert nor the sweep can project an owned row. Migration 368
therefore replaces `eshu_security.reconcile_public_advisories_v1` in place:
`ReconcilePublicAdvisoryRegistrations` derives each projection in Go from the
canonical text and sends it on the element as `projection`, and the definer
stores it with the same compare-and-set on both the same-revision fast path and
the slow path. The policy fingerprint leaves the `projection` key out, so the
first tick after an upgrade backfills an owned row without a revision or epoch
bump.

A row the fence still suppresses is counted as `suppressed`, not `raced`: on a
compare-and-set miss the sweep re-reads the row, and a row still not current
with the same digest means a trigger dropped the write. Two legacy classes
remain that no contracted coordinator can project, because it never owns
`scanner_advisory_owned_instances`:

- An owned instance removed from the policy before the upgrade. The definer
  disabled it, so the single-instance read never refuses it and it is not
  `not_current_rows` backlog. The acknowledgements read still refuses it when a
  hosted-sensitive acknowledgement names it (rule 4 below); the
  `eshu_dp_collector_instance_projection_acked_disabled_not_current_rows` gauge
  and its Warn count exactly these instances.
- An owned instance adopted before the upgrade while the policy is no longer
  explicit, so the definer is not called. The row is enabled, the reader refuses
  it, and the `eshu_dp_collector_instance_projection_not_current_rows` gauge and
  the not-current Warn stay raised. Declaring the policy again also projects it
  on the next tick.

Both are remediated by re-running `bootstrap-data-plane` as the owner role
(#11755). It runs `BackfillCollectorInstanceProjections`
(`collector_instance_projection_repair.go`) right after the Postgres schema
applies: the same `RepairCollectorInstanceProjections` sweep over the bootstrap
connection, whose role owns the fenced table so the 254 fence admits each
compare-and-set. The projection is still derived in Go by
`deriveCollectorInstanceProjection`; there is no SQL copy of it and no extra
migration, `SECURITY DEFINER` function, or operator command. The backfill logs
`repaired_rows`, `raced_rows`, `suppressed_rows`, `not_current_rows` and
`acked_disabled_not_current_rows`. It fails closed: if a row is still
suppressed, the run was not by the owner role, so it returns
`ErrCollectorInstanceProjectionBackfillSuppressed` and the process exits
non-zero instead of leaving an invisible backlog. A rerun over current rows
reads one page and writes nothing.

`acked_disabled_not_current_rows` is exact and computed in Go, not SQL. After a
pass that found rows to repair, one indexed read joins
`collector_terminal_failure_acknowledgements` to the not-current disabled or
deactivated `collector_instances` rows on `(collector_kind, instance_id)` and
selects the distinct raw classes. A class counts only when
`BoundedFailureClassForInstance(kind, class, false)` differs from the same call
with `true`, the test `hostedFlags` applies, and each instance counts once. An
instance named only by hosted-insensitive classes counts 0. Like
`not_current_rows`, the gauge is unlabeled, is recorded on a successful pass
only, and is 0 on a pass that found nothing not current: every not-current row
is listed and tried, so that pass has no row to count and skips both reads. The
coordinator Warn and span attribute carry the count even when `not_current_rows`
is 0. The read runs as the sweep's role, so the coordinator role needs `SELECT` on
`collector_terminal_failure_acknowledgements`; without it the pass records the
`error` outcome, never a silent zero.

Migration 368 must be applied before the new coordinator binary runs. A new
binary against the 254 body fails with `public advisory policy revision
conflict` and its Run exits. A revision advance made against the 254 body
succeeds but leaves a stored fingerprint that includes the projection key; after
368 applies, advance the revision once more (expected N+1, desired N+2).

Core issues no grant. The satellite role is granted named columns only:

```sql
GRANT SELECT (instance_id, collector_kind, enabled, deactivated_at,
              extension_hosted, scan_interval_ns, projection_current)
    ON collector_instances TO eshu_api_admin_read;
GRANT SELECT (work_item_id, collector_kind, collector_instance_id, scope_id,
              status, updated_at, last_failure_class, last_failure_operation)
    ON workflow_work_items TO eshu_api_admin_read;
GRANT SELECT (collector_kind, collector_instance_id, scope_id, failure_class,
              failure_at, acknowledged_at)
    ON collector_terminal_failure_acknowledgements TO eshu_api_admin_read;
```

`last_failure_message` and `last_failure_status_code` carry provider text and
stay ungranted. With this grant, `SELECT configuration`, `SELECT *`, a
whole-row reference, `row_to_json`, and configuration in a `WHERE` clause all
fail with SQLSTATE 42501.

The reference instance read is:

```sql
SELECT enabled, deactivated_at, extension_hosted, scan_interval_ns, projection_current
FROM collector_instances
WHERE instance_id = $1 AND collector_kind = $2
```

Read the result with these rules:

1. No row, `enabled = FALSE`, or a non-NULL `deactivated_at` returns the empty
   page, as `ListTerminalFailures` does.
2. An enabled, live row whose `projection_current` is not TRUE is a store error.
   Never substitute a default interval or hosted flag, and never return an empty
   page for it.
3. Otherwise the window is `terminalFailureCutoff(asOf, scan_interval_ns)`, the
   list is `terminalFailureListQuery`, and each class goes through
   `collector.BoundedFailureClassForInstance` with `extension_hosted`.

`NewProjectedTerminalFailureAckStore`
(`collector_terminal_failure_projected.go`) is the production form of these
rules: the same `TerminalFailureAckStore`, whose instance values come from the
projection instead of configuration. Every other statement is core's own,
including the acknowledgement transaction, so its role needs only the named
columns above plus the acknowledgement table. `ResolveTarget` and the
in-transaction re-resolve of `Acknowledge` apply rules 1 to 3: not found is
`ErrTerminalFailureAckInstanceNotFound` (404 on the route), and a not-current
row is `CollectorInstanceProjectionNotCurrentError`, which matches
`ErrCollectorInstanceProjectionNotCurrent` and writes nothing. A configuration
change by an older writer between the two resolves therefore fails the
acknowledgement after the idempotency claim.

4. `ListTerminalFailureAcks` reads an instance only for a hosted-sensitive
   record, one whose plain and hosted bounded classes differ, by primary key
   over the sorted distinct ids:

```sql
SELECT instance_id, collector_kind, extension_hosted, projection_current
FROM collector_instances
WHERE instance_id = ANY($1::text[])
```

   No row, or a row of another kind, bounds plain, as core's map miss does. A
   current row bounds by its flag whatever its `enabled` or `deactivated_at`.
   Any other row fails the whole read with the typed refusal. This is the
   satellite #321 rule, so a disabled row that the fence keeps not current
   fails this read once a hosted-sensitive acknowledgement names it.

The store's statements never name configuration
(`collector_terminal_failure_projected_test.go`). Its live proof runs it as a
column-granted role and requires all four methods to equal the configured
store (`collector_terminal_failure_projected_live_test.go`), and
`collector_instance_projection_matrix_live_test.go` runs its list on
`seedListFixture` under the reader grant above.
