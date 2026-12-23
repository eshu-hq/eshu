# contentsearch

Reducer-side finalizer for the deferred content substring (pg_trgm) indexes
(#9964).

## Purpose

`ESHU_DEFER_CONTENT_SEARCH_INDEXES=true` (compose's `db-migrate`) applies the
schema without the four trigram indexes and leaves
`content_substring_index_state.state = 'not_built'`. Guarded substring reads
(`eshu_require_content_substring_indexes_ready()`) fail closed until something
publishes `ready`. `bootstrap-index` does that after a cold load; a deployment
that never runs it (local compose runs `eshu-api`, `eshu-reducer`, and the
ingester) answered `/content/files/search` with 503 forever. `Finalizer` closes
that gap. `eshu-reducer` runs it as the `content_search_index_finalize`
background loop (`go/cmd/reducer/content_search_index_finalize_wiring.go`).

## Contract

- `NewFinalizer(database, Options)` takes a pool that is both `db.Queryer` and
  `db.Beginner` (`postgres.SQLDB`). Zero options default to a 30 s poll, a 1 h
  backoff cap, and a 15 min abandoned-claim threshold.
- `Run(ctx)` polls until `ctx` ends and returns nil. The first poll runs at once.
- `Tick(ctx)` is one poll:
  1. Read the singleton state row. `ready` or no row ends the poll: no queue
     read, no gate, no counter, no span.
  2. `not_built`, `failed`, or `building` with a claim older than the threshold
     continues; a younger `building` claim belongs to a live finalizer and ends
     the poll (`reason=building_live`).
  3. One read of content presence and queue drain:
     `EXISTS(content_files)`, `EXISTS(fact_work_items)`, no outstanding work
     item (`status IN (queuestore.OutstandingStatusesSQL)`: pending, retrying,
     claimed, running — terminal failed, dead_letter, and superseded rows do
     not hold the drain open), `EXISTS` a succeeded projector item, no open
     `shared_projection_intents`. This is `localsupervisor`'s predicate with one
     expected projector, so every count is an existence test.
  4. The drain must hold on two consecutive polls; any poll where it does not
     resets the count.
  5. `Gate.Acquire(ctx, "content_search_index_finalize")`. A pause or probe
     error skips the pass (`skipped`, `reason=gate_paused`). The slot is
     released when the pass ends.
  6. `postgres.TryEnsureContentSearchIndexes` builds under
     `pg_try_advisory_xact_lock`, so a poll never waits behind a build another
     session runs (`skipped`, `reason=lock_busy`). It reclaims an abandoned
     `building` claim; a live builder holds the lock for its whole build, so it
     cannot be reclaimed.
- Errors back off, doubling from the poll interval up to `MaxBackoff`, and
  reset on any other outcome. A pass cut short by shutdown is `canceled`.

## Telemetry

| Signal | Meaning |
| --- | --- |
| `eshu_dp_content_search_index_finalize_runs_total{outcome}` | Polls whose trigger held, or whose read failed: `success`, `skipped` (gate pause, lock busy, already ready under the lock), `error`, `canceled`. Ready and waiting polls are not counted. |
| `eshu_dp_content_search_index_finalize_duration_seconds{outcome}` | Wall time of each build attempt. |
| `eshu_dp_content_search_index_finalize_last_success_unixtime` | Last pass that published ready. |
| `content_search_index.finalize` span | One per build attempt. |
| `content_search_index_finalize.*` logs | `idle` and `waiting` (Debug; `waiting` at Info when the reason changes), `started`, `completed`, `skipped`, `failed` (`failure_class`, `next_retry_seconds`), `canceled`. |

## Tests

- `readiness_test.go`: truth tables for the state and drain checks.
- `finalizer_test.go`, `finalizer_telemetry_test.go`: debounce, gate, lock
  outcomes, backoff, cancellation, and emitted signals, on fakes.
- `finalizer_live_test.go`: disposable PostgreSQL proof, gated by
  `ESHU_TEST_CONTENT_INDEX_POSTGRES_DSN` and
  `ESHU_TEST_CONTENT_INDEX_POSTGRES_DISPOSABLE=1`. It covers deferred bootstrap
  to `ready` and concurrency with `EnsureContentSearchIndexes` and a second
  replica.
