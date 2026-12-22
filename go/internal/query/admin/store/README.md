# Admin Postgres Store

The Postgres implementation of the admin `Store` port: durable work-item,
dead-letter, input-invalid-fact, decision, replay-event, and backfill
reads/writes, plus the replay idempotency ledger (`NewStore`).

The port and every row/filter model live in the parent `admin` package;
this package only implements them. Unit tests here run against scripted
queryers; live Postgres proofs live in `admin/live_test.go` and focused
`admin/*_live_test.go` files.

Admin replay, dead-letter, and repository skip update the container-image
identity v2/v3 status authorizations in the same row update as `status`. The
cutover checks require equality for guarded rows. All three actions preserve
claim epoch and last-attempt history; a later reducer claim advances them. The shared replay
and dead-letter UPDATE rechecks terminal status after locking the row so a
concurrent claim cannot be reset by stale selection. Both mutations lock the
selected rows first, in `work_item_id COLLATE "C"` order
(`lockSelectedWorkItemsCTE`), the order the recovery replay and the reducer
batch ack use, so an admin replay never locks shared rows in the opposite
order of a concurrent replay (#8205, 40P01 on main).

Admin replay gives a replayed projector or reducer row a new row's retry
allowance (#11182, #11184): its SET list carries
`queuestore.ReplayRetryAllowanceAssignments`, raising `attempt_count` to at
least 1 (never lowered: it is the claim fence), setting
`replay_attempt_baseline` to that kept `attempt_count`, resetting
`admission_wait_attempts` and `source_paced_waits` to 0, and consuming
`cross_scope_replay_required` (the replayed run is the owed rerun, #11159).
Each replay event records that baseline and the selection-time
`admission_wait_attempts` (`prior_admission_wait_attempts`) for projector
rows; both audit columns stay NULL for reducer rows. Work-item reads return
`replay_attempt_baseline`.

Repository skip selects only pending, retrying, or failed rows, up to 100. It
locks the selected rows still in their selected state first, in
`work_item_id COLLATE "C"` order (`locked` CTE), so a skip never deadlocks
against a replay or the reducer claim sweep over the same rows (#8261), and
rechecks the selected status and eligibility on the locked target row so an
in-flight worker claim or a concurrent status change is not overwritten.

`NewReadStore(db.Queryer)` exposes only inspection methods. API/MCP pass the
guarded reader to this constructor and retain `NewStore` on the writer for
replay, backfill, skip, and dead-letter changes. Read failures never retry on
the writer. Both stores share SQL and result decoders.

`nvd_baseline_trip.go` implements `admin.NVDBaselineTripLatchProvider` on the
writer-backed store, adapting `storage/postgres/vulnerability.NVDBaselineTripLatchStore`
for `POST /api/v0/admin/nvd-baseline-trip/close` (#11135).

`nvd_baseline_control.go` implements `admin.NVDBaselineControlProvider` on the
writer-backed store, adapting `storage/postgres/vulnerability.NVDBaselineControlStore`
for `POST /api/v0/admin/nvd-baseline/pause`, `POST /api/v0/admin/nvd-baseline/resume`,
and `GET /api/v0/admin/nvd-baseline/status` (#10829).

`ClaimReplayIdempotency` claims a key via `INSERT ... ON CONFLICT DO NOTHING
RETURNING created_at`. For reclaimable operations (`inProgressExpiry > 0`), a
conflict on an `in_progress` row with a matching fingerprint and
`created_at < now - inProgressExpiry` executes one atomic CAS reclaim
`UPDATE ... RETURNING created_at`, and losers re-read the row. On claim, the
store opportunistically updates `eshu_dp_admin_replay_ledger_stranded_in_progress`
from `SELECT COUNT(*) FROM admin_replay_requests WHERE status = 'in_progress'
AND created_at < $cutoff` using `admin_replay_requests_status_idx`.
`CompleteReplayIdempotency` fences on `status = 'in_progress' AND created_at =
claimedAt` and returns `admin.ErrReplayIdempotencyClaimLost` when zero rows
are affected. `RequestBackfillKeyed` never reclaims stale `in_progress` rows.
Known limitation: if a first owner applied side effects before crashing prior
to finalize, the CAS reclaim zeroes `replayed_count` and `work_item_ids` and
records only the reclaimed re-run's outcome (state-safe, bounded to ledger
undercount for that crash-plus-late-retry window).
