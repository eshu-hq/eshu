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
  claim epoch, and unexpired lease) and `specs/formal/ProjectorGeneration.tla`
  (`attempt_count` preserved across reopen/reproject, per-scope active generation
  never moves backward, superseded generations never activate). All rows on one
  conflict key compete, the worst case for the conflict fence.
- **Faults**: worker crash (lease lingers until expiry), duplicate enqueue
  (deduped by `(conflict key, generation)`), stale holders writing after a
  reclaim, and reopen debt (`owed`) that only a post-reopen claim can pay.

## Invariants (checked after every step)

1. No double live lease: at most one live claimed row per conflict key and at
   most one live holder per row.
2. Monotonic fencing token and `attempt_count` per row.
3. Stale-write refusal: a superseded claim's heartbeat/ack/fail is never
   accepted (ghost claim epoch is ground truth, as in the TLA specs).
4. An owing (reopened) row is never `succeeded`, and once faults heal the drain
   phase drives every row to a terminal status (eventual drain).

## Reproducing a failure

```sh
go test -race ./internal/replay/dst/...                       # 200-seed sweep
go test ./internal/replay/dst/... -run TestDSTSeedReplay -dst.seed=42
```

A failure prints the seed, the step, the violated invariant, and the last 40
compact trace lines (`step clock event`).

## Exported surface

- `Run(seed int64, cfg Config) error` — one simulation; errors wrap
  `ErrInvariant` / `ErrNotDrained` (`%w`).
- `RunTrace(seed, cfg) []string` — the compact transition trace.
- `Config` / `DefaultConfig()` — workers, steps, lease duration.
- `Config.BrokenFence` — **test-only** fault hook that disables the fence
  token check so `TestDSTBrokenGuardCaughtDeterministically` can prove the
  harness catches a broken guard. Defaults to `false`; never set in production.

## Telemetry

None: this is a hermetic simulation library/test harness with no runtime
surface. Failures surface as Go errors and test output only.
