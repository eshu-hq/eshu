# internal/replay/dst

Fast, hermetic, single-process deterministic simulation harness for queue and
lease interleavings. It complements the live-Postgres contention tests: instead
of relying on OS scheduling, a seeded PRNG scheduler explores randomized claim,
heartbeat, lease-expiry, crash, duplicate-enqueue, and replay interleavings, and
any failure reproduces from one seed.

## How it works

- **Time** comes from `internal/clock.Simulated` (`NewSimulated`, `Advance`).
  Lease expiry is an explicit simulation step, never a sleep.
- **Model** is an in-memory queue/lease model mirroring
  `specs/formal/ReducerLease.tla` (pending/retrying/claimed/succeeded/dead_letter,
  strictly increasing fence token on every claim, holder writes fenced by token,
  claim epoch, and unexpired lease), `specs/formal/ProjectorGeneration.tla`
  (`attempt_count` preserved across reopen/reproject, per-scope active generation
  never moves backward, superseded generations never activate), and
  `specs/formal/ProjectorDuplicateEnqueue.tla` (enqueue keyed by
  `(key, generation)`, insert-or-dedup). The seeded rows span two conflict keys
  (`scope-a`, `scope-b`, two generations each, plus generation 3 via enqueue);
  rows sharing a conflict key compete, the worst case for the conflict fence.
- **Faults**: worker crash (lease lingers until expiry), duplicate enqueue
  (insert-or-dedup by `(conflict key, generation)`), stale holders writing
  after a reclaim, and reopen debt (`owed`) — set by a replay against a
  terminal, claimed, pending, or retrying row — that only a post-reopen claim
  can pay. A flagged (owed) claimed row's ack returns it to `pending`, never
  `succeeded`.

## Invariants (checked after every step, and after each drain claim/ack)

1. No double live lease: at most one live claimed row per conflict key and at
   most one live holder per row.
2. Strict fencing: the token and `attempt_count` each advance by exactly one
   per claim (ghost per-row claim count is ground truth), and never decrease.
   The `tokenNotAdvanced`/`attemptNotAdvanced` test mutants mirror
   `specs/formal/mutants/MutantReducerTokenNotAdvanced.tla`.
3. Stale-write refusal: a superseded claim's heartbeat/ack/fail is never
   accepted (ghost claim epoch is ground truth, as in the TLA specs).
4. An owing (reopened) row is never `succeeded`, and once faults heal the drain
   phase drives every row to a terminal status (eventual drain).
5. At most one row per `(conflict key, generation)`
   (`ProjectorDuplicateEnqueue.tla`).

## Abstracted away / deviations

The model is deliberately narrower than the production SQL it mirrors:

- **Atomic claim vs snapshot/commit**: `doClaim` is one atomic step. The real
  claim is snapshot-select then commit, with the unique live-lease index
  arbitrating commit-time races (and whole-batch rollback on conflict); this
  model has no interleaving between snapshot and commit.
- **One clock vs two-clock skew**: a single `Simulated` clock serves both the
  claimer's application-clock view and the database `clock_timestamp()` view.
  Production skew between the two clocks is not modelled.
- **Fence `claim_until`**: the holder fence checks `now < claimUntil` on that
  one clock alongside the token/epoch equality; the database fence is anchored
  on the database clock and `last_attempt_at` equality, so the boundary is an
  approximation.
- **`keyFree` is live-only**: the conflict-key guard blocks only on other
  *live* (unexpired) claimed rows. Expired claimed siblings, unique-index
  reclaim timing, and partial-index nuances are abstracted to that check.
- **No heartbeat-supersede, no scope fence**: heartbeat only extends the
  lease. The projector's scope-fence bump/recheck and any
  supersede-on-heartbeat behavior are not modelled; superseding happens only
  via the generation check at ack.

## Reproducing a failure

```sh
go test -race ./internal/replay/dst/...                       # 200-seed sweep
go test ./internal/replay/dst/... -run TestDSTSeedReplay -dst.seed=42
go test ./internal/replay/dst/... -run TestDSTSeedReplay -dst.seed=0   # seed 0 works too
```

Seed 0 is a real seed: the test uses the `flag.Visit` sentinel to tell
"-dst.seed=0 was passed" from the flag being unset (which runs the sweep).

A failure prints the seed, the step, the violated invariant, and the last 40
compact trace lines (`step clock event`).

## Exported surface

- `Run(seed int64, cfg Config) error` — one simulation; errors wrap
  `ErrInvariant` (`%w`), and `ErrNotDrained` itself wraps `ErrInvariant`, so
  `errors.Is(err, ErrInvariant)` holds for drain failures too.
- `RunTrace(seed, cfg) []string` — the compact transition trace.
- `Config` / `DefaultConfig()` — workers, steps, lease duration. The
  **test-only** fault hooks (`brokenFence`, `tokenNotAdvanced`,
  `attemptNotAdvanced`) are unexported, so only this package's tests can set
  them; they prove the harness catches a broken fence and the
  token/attempt-not-advanced mutants.

## Telemetry

None: this is a hermetic simulation library/test harness with no runtime
surface. Failures surface as Go errors and test output only.
